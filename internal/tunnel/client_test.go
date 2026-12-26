package tunnel

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func dialOnce(ctx context.Context, addr string) error {
	return Dial(ctx, "ws://"+addr+"/tunnel", "ag_1", "secret", nil)
}

// Only a dial that nobody took counts as unreachable: a server that turns a
// machine down must not be asked again as quickly.
func TestDialUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().String()
	_ = ln.Close()
	if err := dialOnce(t.Context(), closed); !Unreachable(err) {
		t.Errorf("nobody listens: %v", err)
	}
	if err := error(&net.OpError{Op: "dial", Err: context.DeadlineExceeded}); !Unreachable(err) {
		t.Errorf("dropped packets: %v", err)
	}

	srv := httptest.NewServer(NewHub(func(context.Context, string, string) error { return errors.New("bad token") }, nil))
	defer srv.Close()
	if err := dialOnce(t.Context(), srv.Listener.Addr().String()); err == nil || Unreachable(err) {
		t.Errorf("rejected: %v", err)
	}
	if Unreachable(nil) || Unreachable(errors.New("tunnel closed")) {
		t.Error("a tunnel that ended counts as unreachable")
	}
}

// A server that takes the connection and never answers does not hold a dial
// up.
func TestDialHandshakeTimeout(t *testing.T) {
	old := dialClient
	t.Cleanup(func() { dialClient = old })
	dialClient = &http.Client{Transport: old.Transport, Timeout: 20 * time.Millisecond}
	ln, err := net.Listen("tcp", "127.0.0.1:0") // the kernel completes the connection
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := dialOnce(ctx, ln.Addr().String()); err == nil || ctx.Err() != nil || Unreachable(err) {
		t.Fatalf("silent server: %v, %v", err, ctx.Err())
	}
}
