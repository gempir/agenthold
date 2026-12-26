//go:build linux

package firecracker

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"time"

	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/sandboxd"
)

// tunnelAnswer is how long the tunnel has to answer a shutdown request before
// the host also asks the guest's init directly.
const tunnelAnswer = time.Second

// askShutdown asks the guest to power off until it says it will: through the
// tunnel, and if that fails or does not answer in time, through init, which
// needs neither the network nor a working daemon. Asking twice is harmless.
// It returns at once; call end when the VM is gone or out of time.
func (d *Driver) askShutdown(ctx context.Context, id sandbox.ID, m *manifest) (end func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if d.cfg.Shutdown != nil {
			asked := make(chan error, 1)
			go func() { asked <- d.cfg.Shutdown(ctx, id) }()
			select {
			case err := <-asked:
				if err == nil {
					return
				}
			case <-time.After(tunnelAnswer):
			}
		}
		if ctx.Err() != nil {
			return
		}
		// x86 only. Also reaches a sandboxd that does not know ShutdownPort.
		a := newAPI(d.socket(id))
		_ = a.action(ctx, "SendCtrlAltDel")
		a.close()
		// Retried: a booting guest does not listen yet, an old one never does.
		for m.Resumable && d.askInit(ctx, id) != nil {
			if delay(ctx, 50*time.Millisecond) != nil {
				return
			}
		}
	}()
	// Waited for, so that no request can reach the machine's next boot.
	return func() { cancel(); <-done }
}

// askInit sends one shutdown request to the guest's init.
func (d *Driver) askInit(ctx context.Context, id sandbox.ID) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	conn, r, err := d.dialGuest(ctx, id, sandboxd.ShutdownPort)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err = io.WriteString(conn, sandboxd.ShutdownRequest); err != nil {
		return err
	}
	b := make([]byte, len(sandboxd.ShutdownReply))
	if _, err = io.ReadFull(r, b); err != nil {
		return err
	}
	if string(b) != sandboxd.ShutdownReply {
		return errors.New("unexpected reply to the shutdown request")
	}
	return nil
}

// dialGuest connects to a vsock port of the guest through Firecracker
// (CONNECT <port>, see Firecracker docs/vsock.md). Read from the reader, not
// from the connection, which closes when ctx ends.
func (d *Driver) dialGuest(ctx context.Context, id sandbox.ID, port uint32) (net.Conn, *bufio.Reader, error) {
	conn, err := dialSocket(ctx, filepath.Join(d.jailRoot(id), strings.TrimPrefix(vsockPath, "/")))
	if err != nil {
		return nil, nil, err
	}
	context.AfterFunc(ctx, func() { _ = conn.Close() })
	r := bufio.NewReader(conn)
	line := []byte(nil)
	if _, err = fmt.Fprintf(conn, "CONNECT %d\n", port); err == nil {
		line, err = r.ReadSlice('\n')
	}
	if err == nil && !strings.HasPrefix(string(line), "OK ") {
		err = fmt.Errorf("%q", strings.TrimSpace(string(line)))
	}
	if err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("vsock connect: %w", err)
	}
	return conn, r, nil
}
