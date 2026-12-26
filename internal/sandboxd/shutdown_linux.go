//go:build linux

package sandboxd

import (
	"fmt"
	"log/slog"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// serveShutdown accepts the host's shutdown requests on ShutdownPort for as
// long as the VM runs.
func serveShutdown(log *slog.Logger, shutdown func()) {
	fd, err := listenShutdown()
	if err != nil {
		log.Warn("shutdown listener", "err", err)
		return
	}
	for {
		nfd, from, err := unix.Accept4(fd, unix.SOCK_CLOEXEC)
		if err != nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		// The guest kernel has no vsock loopback, so nothing else can connect.
		if a, ok := from.(*unix.SockaddrVM); !ok || a.CID != unix.VMADDR_CID_HOST {
			_ = unix.Close(nfd)
			continue
		}
		tv := unix.NsecToTimeval(time.Second.Nanoseconds())
		_ = unix.SetsockoptTimeval(nfd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv)
		_ = unix.SetsockoptTimeval(nfd, unix.SOL_SOCKET, unix.SO_SNDTIMEO, &tv)
		c := os.NewFile(uintptr(nfd), "vsock-shutdown-conn")
		if err := answerShutdown(c, shutdown); err != nil {
			log.Warn("shutdown request", "err", err)
		}
		_ = c.Close()
	}
}

func listenShutdown() (int, error) {
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	if err := unix.Bind(fd, &unix.SockaddrVM{CID: unix.VMADDR_CID_ANY, Port: ShutdownPort}); err != nil {
		_ = unix.Close(fd)
		return -1, fmt.Errorf("bind: %w", err)
	}
	if err := unix.Listen(fd, 4); err != nil {
		_ = unix.Close(fd)
		return -1, fmt.Errorf("listen: %w", err)
	}
	return fd, nil
}
