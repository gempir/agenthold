//go:build linux

package sandboxd

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// fitrimIoctl is Linux's FITRIM (_IOWR('X', 121, struct fstrim_range)).
const fitrimIoctl = 0xc0185879

type fstrimRange struct {
	start  uint64
	length uint64
	minlen uint64
}

// trimFS issues a best-effort FITRIM ioctl on the filesystem at path so freed
// blocks in sparse ext4 backing files can be reclaimed by the host when
// supported.
func trimFS(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	r := fstrimRange{start: 0, length: ^uint64(0), minlen: 0}
	_, _, _ = unix.Syscall(unix.SYS_IOCTL, f.Fd(), fitrimIoctl, uintptr(unsafe.Pointer(&r)))
}
