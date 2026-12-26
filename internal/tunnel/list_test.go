package tunnel

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

func TestListReplyOfAnySize(t *testing.T) {
	long := strings.Repeat("x", 200)
	for name, n := range map[string]int{"empty": 0, "small": 3, "over one frame": 20_000} {
		in := ListReply{Path: "/home/agent/big", Entries: make([]FileInfo, n)}
		for i := range in.Entries {
			in.Entries[i] = FileInfo{Name: long, Size: int64(i)}
		}
		var stream bytes.Buffer
		if err := WriteListReply(&stream, in); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// Servers before data-framed listings read one JSON frame.
		if typ := FrameType(stream.Bytes()[0]); (typ == FrameJSON) != (n < 20_000) {
			t.Fatalf("%s: frame type %d", name, typ)
		}
		s := NewClient("ag_1", func(context.Context, Open) (io.ReadWriteCloser, error) {
			return nopCloser{&stream}, nil
		})
		out, err := s.List(t.Context(), "big")
		if err != nil || out.Path != in.Path || len(out.Entries) != n || (n > 0 && out.Entries[n-1] != in.Entries[n-1]) {
			t.Fatalf("%s: %d entries, err = %v", name, len(out.Entries), err)
		}
	}
}

type nopCloser struct{ io.ReadWriter }

func (nopCloser) Close() error { return nil }

func TestListReportsErrorsAndCutReplies(t *testing.T) {
	list := func(stream []byte) error {
		s := NewClient("ag_1", func(context.Context, Open) (io.ReadWriteCloser, error) {
			return nopCloser{bytes.NewBuffer(stream)}, nil
		})
		_, err := s.List(t.Context(), "big")
		return err
	}
	var b bytes.Buffer
	_ = WriteError(&b, io.ErrNoProgress)
	if err := list(b.Bytes()); err == nil || err.Error() != io.ErrNoProgress.Error() {
		t.Fatalf("remote error = %v", err)
	}
	b.Reset()
	if err := WriteListReply(&b, ListReply{Entries: []FileInfo{{Name: strings.Repeat("x", 2*MaxFrame)}}}); err != nil {
		t.Fatal(err)
	}
	if err := list(b.Bytes()[:b.Len()-100]); err == nil {
		t.Fatal("a cut reply was accepted")
	}
}
