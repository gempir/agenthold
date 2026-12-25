package diskcopy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

const diskSize = 8 << 20

// writeSparse makes an 8 MiB file with a little data in a few places, one run
// of explicit zeros inside a data extent, and holes everywhere else.
func writeSparse(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = f.Truncate(diskSize); err != nil {
		t.Fatal(err)
	}
	pattern := func(seed byte, n int) []byte {
		unit := make([]byte, 256)
		for i := range unit {
			unit[i] = seed + byte(i)
		}
		b := bytes.Repeat(unit, n/len(unit)+1)
		return b[:n]
	}
	for _, w := range []struct {
		off  int64
		data []byte
	}{
		{0, pattern(1, 8192)},
		{1 << 20, pattern(2, 1<<20+8192)},             // spans more than one 1 MiB chunk
		{4<<20 + 100, append(make([]byte, 20000), 7)}, // data after explicit zeros, unaligned
		{diskSize - 4096, pattern(3, 4096)},           // the very last block
	} {
		if _, err = f.WriteAt(w.data, w.off); err != nil {
			t.Fatal(err)
		}
	}
}

func allocated(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Sys().(*syscall.Stat_t).Blocks * 512
}

func equal(t *testing.T, a, b string) {
	t.Helper()
	x, err := os.ReadFile(a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := os.ReadFile(b)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(x, y) {
		t.Fatal("copy differs from the source")
	}
}

func TestSparseCopyKeepsContentAndHoles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.ext4"), filepath.Join(dir, "dst.ext4")
	writeSparse(t, src)
	m, err := Copy(context.Background(), src, dst, Options{NoReflink: true})
	if err != nil {
		t.Fatal(err)
	}
	if m != Sparse {
		t.Fatalf("method %s", m)
	}
	equal(t, src, dst)
	st, _ := os.Stat(dst)
	if st.Size() != diskSize || st.Mode().Perm() != 0o600 {
		t.Fatalf("size %d mode %v", st.Size(), st.Mode())
	}
	// About 1.5 MiB of data in an 8 MiB file: when the host filesystem itself
	// stores the source sparsely, the copy must keep holes too.
	source := allocated(t, src)
	if source >= diskSize/2 {
		return
	}
	if got := allocated(t, dst); got > source+(1<<20) || got > diskSize/2 {
		t.Fatalf("copy allocates %d bytes (source %d): holes were not kept", got, source)
	}
}

func TestDefaultCopyFallsBackWithoutReflink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	writeSparse(t, src)
	m, err := Copy(context.Background(), src, dst, Options{})
	if err != nil {
		t.Fatal(err)
	}
	// Whether this filesystem has reflinks depends on the machine; the result
	// must be right either way.
	if m != Reflink && m != Sparse {
		t.Fatalf("method %q", m)
	}
	t.Logf("copied by %s", m)
	equal(t, src, dst)
}

func TestCancelMidCopyLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	writeSparse(t, src)
	ctx, cancel := context.WithCancel(context.Background())
	chunks := 0
	chunkHook = func() {
		if chunks++; chunks == 2 {
			cancel()
		}
	}
	t.Cleanup(func() { chunkHook = nil })
	if _, err := Copy(ctx, src, dst, Options{NoReflink: true}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a cancelled copy left %s behind (%v)", dst, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("unexpected files: %v", entries)
	}
}

func TestSourceThatShrinksFailsTheCopy(t *testing.T) {
	// Cut off between extents (after the first chunk), and in the middle of
	// the 1.5 MiB extent (after its first chunk): neither may yield a zero tail.
	for name, tc := range map[string]struct {
		after int
		to    int64
	}{"between extents": {1, 512 << 10}, "inside an extent": {2, 1<<20 + 512<<10}} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
			writeSparse(t, src)
			chunks := 0
			chunkHook = func() {
				if chunks++; chunks == tc.after {
					if err := os.Truncate(src, tc.to); err != nil {
						t.Error(err)
					}
				}
			}
			t.Cleanup(func() { chunkHook = nil })
			if _, err := Copy(context.Background(), src, dst, Options{NoReflink: true}); !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("err = %v", err)
			}
			if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a short copy was left behind: %v", err)
			}
		})
	}
}
