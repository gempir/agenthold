package tunnel

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

// halfClosed is a stream like yamux's: after Close the other side can still answer.
type halfClosed struct {
	*io.PipeReader
	closed chan struct{}
}

func (h halfClosed) Write(p []byte) (int, error) { return len(p), nil }
func (h halfClosed) Close() error                { close(h.closed); return nil }

// sandboxd answers a cancelled status with what it has: no branch.
func TestGitTimeoutIsNoAnswer(t *testing.T) {
	s := NewClient("ag_1", func(context.Context, Open) (io.ReadWriteCloser, error) {
		r, w := io.Pipe()
		closed := make(chan struct{})
		go func() {
			<-closed
			_ = WriteJSON(w, GitReply{Repo: &GitRepo{Path: "repo", Detached: true}})
		}()
		return &onceCloser{halfClosed: halfClosed{r, closed}}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if r, err := s.Git(ctx, GitRequest{Action: GitStatus}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("reply = %+v, err = %v", r.Repo, err)
	}
}

// onceCloser allows the second Close every operation does.
type onceCloser struct {
	halfClosed
	done bool
}

func (o *onceCloser) Close() error {
	if o.done {
		return nil
	}
	o.done = true
	return o.halfClosed.Close()
}
