package node

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/sandbox/fake"

	"github.com/gempir/agenthold/internal/tunnel"
)

type wireTestBackend struct {
	*Local
	waiting  chan struct{}
	canceled chan struct{}
}

func (b *wireTestBackend) OpenStream(ctx context.Context, _ string, _ tunnel.Open) (io.ReadWriteCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a, c := net.Pipe()
	go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
	return a, nil
}

func (b *wireTestBackend) WaitConnected(ctx context.Context, _ string) error {
	close(b.waiting)
	<-ctx.Done()
	close(b.canceled)
	return ctx.Err()
}

func remoteFixture(t *testing.T) (*Remote, *wireTestBackend, <-chan error) {
	t.Helper()
	a, b := net.Pipe()
	local := NewLocal(fake.New(t.TempDir()), nil)
	local.SetDataDir(t.TempDir())
	backend := &wireTestBackend{Local: local, waiting: make(chan struct{}), canceled: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- ServeRemote(t.Context(), b, backend, ServeOptions{}) }()
	remote, err := AcceptRemote(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = remote.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("node server did not stop")
		}
	})
	return remote, backend, done
}

func TestRemoteStreamAndBackendCancellation(t *testing.T) {
	t.Parallel()
	r, b, _ := remoteFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stream, err := r.OpenStream(ctx, "remote-agent", tunnel.Open{Op: tunnel.OpHarness})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	data := bytes.Repeat([]byte{0, 0, 0, 4, 't', 'e', 's', 't'}, 65536)
	sent := make(chan error, 1)
	go func() { _, err := stream.Write(data); sent <- err }()
	out := make([]byte, len(data))
	if _, err = io.ReadFull(stream, out); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, data) {
		t.Fatal("stream framing consumed application bytes")
	}
	if err = <-sent; err != nil {
		t.Fatal(err)
	}
	waitCtx, stop := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() { result <- r.WaitConnected(waitCtx, "remote-agent") }()
	select {
	case <-b.waiting:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stop()
	select {
	case err = <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("caller cancellation: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-b.canceled:
	case <-ctx.Done():
		t.Fatal("remote cancellation did not reach backend")
	}
}

func TestRemoteGuestOriginatedStreams(t *testing.T) {
	t.Parallel()
	r, b, _ := remoteFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	source, guest := net.Pipe()
	defer guest.Close()
	done := make(chan struct{})
	go func() {
		select {
		case b.incoming <- incomingStream{info: Incoming{AgentID: "remote-agent", Open: tunnel.Open{Op: tunnel.OpPlatform, Tool: "ask"}}, stream: source, done: done}:
		case <-ctx.Done():
			_ = source.Close()
		}
	}()
	info, controller, err := r.NextIncoming(ctx)
	if err != nil || info.AgentID != "remote-agent" || info.Open.Tool != "ask" {
		t.Fatalf("incoming: %+v %v", info, err)
	}
	go func() { _, _ = guest.Write([]byte("guest request")) }()
	buf := make([]byte, len("guest request"))
	if _, err = io.ReadFull(controller, buf); err != nil || string(buf) != "guest request" {
		t.Fatalf("guest stream: %q %v", buf, err)
	}
	_ = controller.Close()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("guest stream ownership was not released")
	}
	a, c := net.Pipe()
	defer c.Close()
	go func() {
		select {
		case b.proxy.requests <- interceptEvent{info: InterceptRequest{AgentID: "remote-agent", Index: 7}, stream: a}:
		case <-ctx.Done():
			_ = a.Close()
		}
	}()
	intercept, response, err := r.NextIntercept(ctx)
	if err != nil || intercept.Index != 7 {
		t.Fatalf("intercept: %+v %v", intercept, err)
	}
	go func() { _, _ = response.Write([]byte("controller reply")); _ = response.Close() }()
	buf = make([]byte, len("controller reply"))
	if _, err = io.ReadFull(c, buf); err != nil || string(buf) != "controller reply" {
		t.Fatalf("intercept stream: %q %v", buf, err)
	}
}

type notingDriver struct {
	sandbox.Driver
	installing, installed sandbox.ID
	pages                 sandbox.HarnessPages
}

func (d *notingDriver) HarnessInstalling(_ context.Context, id sandbox.ID) error {
	d.installing = id
	return nil
}

func (d *notingDriver) HarnessInstalled(_ context.Context, id sandbox.ID, pages sandbox.HarnessPages) error {
	d.installed, d.pages = id, pages
	return nil
}

func TestRemoteHarnessNoter(t *testing.T) {
	remote, backend, _ := remoteFixture(t)
	want := sandbox.HarnessPages{New: [][2]int64{{1, 5}, {7, 9}}, OldLayer: [][2]int64{{3, 4}}}
	tell := func() {
		t.Helper()
		if err := remote.HarnessInstalling(t.Context(), "a1"); err != nil {
			t.Fatal(err)
		}
		if err := remote.HarnessInstalled(t.Context(), "a2", want); err != nil {
			t.Fatal(err)
		}
	}
	tell() // to a driver that reads nothing ahead
	d := &notingDriver{Driver: backend.driver}
	backend.driver = d
	tell()
	if d.installing != "a1" || d.installed != "a2" || !reflect.DeepEqual(d.pages, want) {
		t.Errorf("the driver got %+v", d)
	}
}
