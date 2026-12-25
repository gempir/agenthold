package tunnel

import (
	"bytes"
	"context"
	"io"
	"net"
	"testing"
)

// A guest that streams a log forever cannot make a capped reader buffer it.
func TestServiceLogsCapped(t *testing.T) {
	s := NewClient("ag_1", func(ctx context.Context, o Open) (io.ReadWriteCloser, error) {
		srv, cli := net.Pipe()
		go func() {
			defer srv.Close()
			_ = WriteJSON(srv, OK{OK: true})
			chunk := bytes.Repeat([]byte("x"), 64<<10)
			for {
				if err := WriteFrame(srv, FrameData, chunk); err != nil {
					return
				}
			}
		}()
		return cli, nil
	})
	var buf bytes.Buffer
	if err := s.ServiceLogs(context.Background(), "x", 10, false, &buf, 1<<20); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 1<<20 {
		t.Fatalf("read %d bytes", buf.Len())
	}
}
