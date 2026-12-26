package runtimeassets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// placedImage is a verified base image in a data directory, as pull.sh leaves it: older than
// recordSettle. The tests run on platforms without a boot id too.
func placedImage(t *testing.T) (path string, want artifact, prepareAgain func() (*ImageCheck, error)) {
	t.Helper()
	old := bootID
	bootID = func() (string, error) { return "boot-1", nil }
	t.Cleanup(func() { bootID = old })
	m, files, raw, _ := fixture(t)
	dir := privateDir(t)
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(real, "base", m.Base.SHA256+".ext4")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return path, m.Base.artifact, func() (*ImageCheck, error) {
		p, err := prepareT(context.Background(), dir, files, nil, Options{Log: slog.New(slog.DiscardHandler)})
		if p.Check != nil {
			p.Check.delay = 0
		}
		return p.Check, err
	}
}

// writeRecord writes the record a verification leaves once the image has settled, without the wait.
func writeRecord(t *testing.T, path, sha string, change func(*record)) {
	t.Helper()
	id, err := identify(path)
	if err != nil {
		t.Fatal(err)
	}
	r := record{Format: recordFormat, SHA256: sha, fileID: id}
	if change != nil {
		change(&r)
	}
	data, _ := json.Marshal(r)
	if err := os.WriteFile(recordPath(path), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func overwrite(t *testing.T, path string, b []byte, at int64) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(b, at); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRecordSkipsTheHashUntilTheCheck(t *testing.T) {
	path, want, again := placedImage(t)
	writeRecord(t, path, want.SHA256, nil)
	c, err := again()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.images) != 1 || c.images[0].path != path {
		t.Fatalf("images left to check: %+v", c.images)
	}
	c.Run(context.Background())
	if err := c.Err(path); err != nil {
		t.Fatal(err)
	}
	if !recorded(path, want) {
		t.Fatal("the check dropped the record of a good image")
	}
}

func TestFullVerificationLeavesARecordOnceSettled(t *testing.T) {
	path, want, _ := placedImage(t)
	if ok, err := verifyAndRecord(context.Background(), path, want, asIs); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if recorded(path, want) {
		t.Fatal("recorded an image that changed a moment ago: a write in the same clock tick would not show")
	}
	settle := recordSettle
	recordSettle = 10 * time.Millisecond
	t.Cleanup(func() { recordSettle = settle })
	time.Sleep(100 * time.Millisecond)
	if ok, err := verifyAndRecord(context.Background(), path, want, asIs); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if !recorded(path, want) {
		t.Fatal("no record")
	}
	if fi, err := os.Stat(recordPath(path)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi, err)
	}
}

// Everything that does not match in full is hashed before use, so corrupt content is refused.
func TestRecordOfAnotherStateIsNotTrusted(t *testing.T) {
	flip := func(t *testing.T, path string) { overwrite(t, path, []byte("X"), 5) }
	for name, tamper := range map[string]func(t *testing.T, path, sha string){
		"no record": func(t *testing.T, path, _ string) { flip(t, path) },
		"changed content": func(t *testing.T, path, sha string) {
			writeRecord(t, path, sha, nil)
			time.Sleep(20 * time.Millisecond)
			flip(t, path)
		},
		"changed content, mtime put back": func(t *testing.T, path, sha string) {
			writeRecord(t, path, sha, nil)
			fi, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(20 * time.Millisecond)
			flip(t, path)
			if err := os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
				t.Fatal(err)
			}
		},
		"replaced file": func(t *testing.T, path, sha string) {
			writeRecord(t, path, sha, nil)
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			b[5] ^= 1
			if err := os.WriteFile(path+".new", b, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path+".new", path); err != nil {
				t.Fatal(err)
			}
		},
		"truncated": func(t *testing.T, path, sha string) {
			writeRecord(t, path, sha, nil)
			if err := os.Truncate(path, 100); err != nil {
				t.Fatal(err)
			}
		},
		"record of another digest": func(t *testing.T, path, _ string) {
			flip(t, path)
			writeRecord(t, path, strings.Repeat("0", 64), nil)
		},
		"record of another boot": func(t *testing.T, path, sha string) {
			flip(t, path)
			writeRecord(t, path, sha, func(r *record) { r.Boot = "boot-0" })
		},
		"record of another format": func(t *testing.T, path, sha string) {
			flip(t, path)
			writeRecord(t, path, sha, func(r *record) { r.Format++ })
		},
		"unreadable record": func(t *testing.T, path, _ string) {
			flip(t, path)
			if err := os.WriteFile(recordPath(path), []byte(`{"format":1,`), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"record others can write": func(t *testing.T, path, sha string) {
			flip(t, path)
			writeRecord(t, path, sha, nil)
			if err := os.Chmod(recordPath(path), 0o666); err != nil {
				t.Fatal(err)
			}
		},
		"record is a symlink": func(t *testing.T, path, sha string) {
			flip(t, path)
			writeRecord(t, path, sha, nil)
			if err := os.Rename(recordPath(path), path+".r"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(path+".r", recordPath(path)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			path, want, again := placedImage(t)
			tamper(t, path, want.SHA256)
			if _, err := again(); !errors.Is(err, errChecksum) {
				t.Fatalf("a corrupt image was accepted: %v", err)
			}
			if _, err := os.Lstat(recordPath(path)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the record of a corrupt image remains: %v", err)
			}
		})
	}
}

// Bit rot below the filesystem changes no metadata: only the check can see it.
func TestCheckCatchesSilentCorruption(t *testing.T) {
	path, want, again := placedImage(t)
	overwrite(t, path, []byte("X"), 5)
	writeRecord(t, path, want.SHA256, nil)
	c, err := again()
	if err != nil {
		t.Fatalf("the record matches, so this start goes ahead: %v", err)
	}
	if err := c.Err(path); err != nil {
		t.Fatalf("refused before it was checked: %v", err)
	}
	c.Run(context.Background())
	if err := c.Err(path); !errors.Is(err, errChecksum) {
		t.Fatalf("Err after the check = %v", err)
	}
	if err := c.Err(path + "x"); err != nil {
		t.Fatalf("another image is refused too: %v", err)
	}
	if _, err := again(); !errors.Is(err, errChecksum) {
		t.Fatalf("the next start accepted it: %v", err)
	}
}

func TestCheckStopsWithTheServer(t *testing.T) {
	path, want, again := placedImage(t)
	writeRecord(t, path, want.SHA256, nil)
	c, err := again()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.Run(ctx)
	c.check(ctx, c.images[0])
	if c.Err(path) != nil || !recorded(path, want) {
		t.Fatal("a check that was cut short counts as a failed one")
	}
	var none *ImageCheck
	none.Run(context.Background())
	if none.Err(path) != nil {
		t.Fatal("nothing to check, yet refused")
	}
}

func TestPassingTroubleIsNotCorruption(t *testing.T) {
	for err, want := range map[error]bool{errChecksum: true, syscall.EIO: true, syscall.EMFILE: false, os.ErrNotExist: false, nil: false} {
		if corrupt(err) != want {
			t.Errorf("corrupt(%v) = %v", err, !want)
		}
	}
}

func TestSweepRecordsOfPrunedImages(t *testing.T) {
	path, want, again := placedImage(t)
	writeRecord(t, path, want.SHA256, nil)
	gone := filepath.Join(filepath.Dir(path), "."+strings.Repeat("9", 64)+".ext4.verified")
	if err := os.WriteFile(gone, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := again(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(gone); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("record of a pruned image remains")
	}
	if !recorded(path, want) {
		t.Fatal("swept the record of an image in use")
	}
}

func TestRestingReaderReadsEverything(t *testing.T) {
	r := &restingReader{ctx: context.Background(), r: bytes.NewReader([]byte("abc")), since: time.Now().Add(-11 * time.Millisecond)}
	b := make([]byte, 8)
	if n, err := r.Read(b); n != 3 || err != nil {
		t.Fatal(n, err)
	}
}
