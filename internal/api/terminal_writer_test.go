package api

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
)

func TestCoalescingWSWriterCoalescesAndPreservesOrder(t *testing.T) {
	t.Parallel()
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var (
		mu     sync.Mutex
		frames [][]byte
		calls  int
	)
	w := newCoalescingWSWriter(t.Context(), func(_ context.Context, p []byte) error {
		cp := append([]byte(nil), p...)
		mu.Lock()
		calls++
		c := calls
		frames = append(frames, cp)
		mu.Unlock()
		if c == 1 {
			close(firstStarted)
			<-releaseFirst
		}
		return nil
	}, 64*1024)

	if _, err := w.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	<-firstStarted
	// While the first write is in flight, subsequent small chunks should coalesce.
	for _, s := range []string{"b", "c", "d", "e"} {
		if _, err := w.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	close(releaseFirst)
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(frames) != 2 {
		t.Fatalf("got %d frames %q, want 2 coalesced frames", len(frames), frames)
	}
	if string(frames[0]) != "a" || string(frames[1]) != "bcde" {
		t.Fatalf("frames = %q, want [\"a\" \"bcde\"]", frames)
	}
}

func TestCoalescingWSWriterErrorPropagation(t *testing.T) {
	t.Parallel()
	wantErr := errors.New("socket closed")
	w := newCoalescingWSWriter(t.Context(), func(_ context.Context, _ []byte) error {
		return wantErr
	}, 16)

	_, _ = w.Write(bytes.Repeat([]byte("x"), 32))
	err := w.Flush()
	if !errors.Is(err, wantErr) {
		t.Fatalf("Flush err = %v, want %v", err, wantErr)
	}
	if _, err := w.Write([]byte("y")); !errors.Is(err, wantErr) {
		t.Fatalf("post-error Write err = %v, want %v", err, wantErr)
	}
}
