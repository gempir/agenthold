package diskcopy

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestStreamRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.ext4"), filepath.Join(dir, "dst.ext4")
	writeSparse(t, src)
	var buf bytes.Buffer
	if err := WriteStream(context.Background(), src, &buf); err != nil {
		t.Fatal(err)
	}
	if buf.Len() > 3<<20 {
		t.Fatalf("stream of a mostly empty disk is %d bytes", buf.Len())
	}
	var last int64
	info, err := ReadStream(context.Background(), &buf, dst, 0, func(n int64) { last = n })
	if err != nil {
		t.Fatal(err)
	}
	if info.Size != diskSize || last != info.DataBytes || info.DataBytes == 0 {
		t.Fatalf("info = %+v, last progress %d", info, last)
	}
	a, _ := os.ReadFile(src)
	b, _ := os.ReadFile(dst)
	if !bytes.Equal(a, b) {
		t.Fatal("copy differs from the source")
	}
	if got := allocated(t, dst); got > allocated(t, src) {
		t.Fatalf("copy allocates %d bytes, source %d", got, allocated(t, src))
	}
	in, err := Inspect(src)
	if err != nil || in.Size != diskSize || in.DataBytes < info.DataBytes {
		t.Fatalf("Inspect = %+v, %v (stream carried %d)", in, err, info.DataBytes)
	}
}

func TestStreamRejectsCorruption(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.ext4")
	writeSparse(t, src)
	var buf bytes.Buffer
	if err := WriteStream(context.Background(), src, &buf); err != nil {
		t.Fatal(err)
	}
	good := buf.Bytes()
	cases := map[string][]byte{
		"flipped":   func() []byte { b := bytes.Clone(good); b[100] ^= 1; return b }(),
		"truncated": good[:len(good)-40],
		"empty":     nil,
	}
	for name, data := range cases {
		dst := filepath.Join(dir, name+".ext4")
		_, err := ReadStream(context.Background(), bytes.NewReader(data), dst, 0, nil)
		if !errors.Is(err, ErrCorruptStream) {
			t.Errorf("%s: err = %v, want ErrCorruptStream", name, err)
		}
		if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
			t.Errorf("%s: partial file left behind", name)
		}
	}
	if _, err := ReadStream(context.Background(), bytes.NewReader(good), filepath.Join(dir, "big.ext4"), diskSize-1, nil); !errors.Is(err, ErrCorruptStream) {
		t.Errorf("oversized disk: err = %v", err)
	}
}

func TestStreamCancel(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.ext4")
	writeSparse(t, src)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var buf bytes.Buffer
	if err := WriteStream(ctx, src, &buf); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}
