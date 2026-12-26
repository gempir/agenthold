package firecracker

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/gempir/agenthold/internal/sandbox"
)

// uncached writes a file of pages pages and drops it from the page cache.
// tmpfs keeps everything there, so the test needs a disk.
func uncached(t *testing.T, path string, pages int) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(bytes.Repeat([]byte{1}, pages*pageBytes)); err != nil {
		t.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	drop(t, path)
	if rs, err := residentPages(path); err != nil || len(rs) > 0 {
		t.Skipf("the page cache of %s cannot be dropped: %v, %v", path, rs, err)
	}
}

func drop(t *testing.T, path string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED); err != nil {
		t.Fatal(err)
	}
}

// readGuest reads pages of a file as the VM would: only those.
func readGuest(t *testing.T, path string, rs ...pageRange) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_RANDOM); err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if _, err := f.ReadAt(make([]byte, (r.to-r.from)*pageBytes), r.from*pageBytes); err != nil {
			t.Fatal(err)
		}
	}
}

// sleeping is a stopped machine whose files are on disk only.
func sleeping(t *testing.T) (d *Driver, id sandbox.ID, home string) {
	t.Helper()
	d, id = unitDriver(t), "a1"
	d.reading = make(chan struct{}, 1)
	if err := os.MkdirAll(d.dir(id), 0o700); err != nil {
		t.Fatal(err)
	}
	files := t.TempDir()
	d.initrd, d.cfg.KernelPath = filepath.Join(files, "initrd"), filepath.Join(files, "kernel")
	m := manifest{BaseImagePath: filepath.Join(files, "base")}
	home = filepath.Join(d.dir(id), "home.ext4")
	for _, f := range []string{d.initrd, d.cfg.KernelPath, m.BaseImagePath, filepath.Join(d.dir(id), "overlay.ext4")} {
		uncached(t, f, 4)
	}
	uncached(t, home, 2000)
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.dir(id), "state.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return d, id, home
}

func TestAWakeReadsAheadWhatTheLastOneRead(t *testing.T) {
	d, id, home := sleeping(t)
	first := d.readAhead(t.Context(), id)
	if first == nil || first.pagesRead() != 0 {
		t.Fatalf("without a note: %+v", first)
	}
	used := []pageRange{{10, 20}, {1000, 1100}}
	readGuest(t, home, used...)
	if err := d.writeWakeNote(first); err != nil {
		t.Fatal(err)
	}
	if w := d.readAhead(t.Context(), id); w != nil {
		t.Errorf("everything is in memory, but it read %d pages", w.pagesRead())
	}

	drop(t, home)
	w := d.readAhead(t.Context(), id)
	if w == nil {
		t.Fatal("nothing was read")
	}
	<-w.done
	if got, err := residentPages(home); err != nil || !slices.Equal(got, used) {
		t.Errorf("in memory: %v, %v, want %v", got, err, used)
	}
	if err := d.writeWakeNote(w); err != nil {
		t.Fatal(err)
	}
	var note wakeNote
	data, err := os.ReadFile(d.wakeNotePath(id))
	if err != nil || json.Unmarshal(data, &note) != nil || !slices.Equal(note.Files[home], used) {
		t.Errorf("the note changed to %s, %v", data, err)
	}
}

func TestAnUnusableNoteIsIgnored(t *testing.T) {
	d, id, home := sleeping(t)
	for _, note := range []string{"", "{", `{"files":{"` + home + `":[[5,1]]}}`, `{"files":{"` + home + `":[[-1,1]]}}`} {
		if err := os.WriteFile(d.wakeNotePath(id), []byte(note), 0o600); err != nil {
			t.Fatal(err)
		}
		if w := d.readAhead(t.Context(), id); w == nil || w.pagesRead() != 0 {
			t.Errorf("note %q: %+v", note, w)
		}
	}
	// Past the end of the file, as after a smaller disk took its place.
	if err := os.WriteFile(d.wakeNotePath(id), []byte(`{"files":{"`+home+`":[[1990,900000]]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w := d.readAhead(t.Context(), id)
	if w == nil {
		t.Fatal("nothing was read")
	}
	<-w.done
}

func TestStoppingEndsTheReading(t *testing.T) {
	d, id, home := sleeping(t)
	if err := os.WriteFile(d.wakeNotePath(id), []byte(`{"files":{"`+home+`":[[0,2000]]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	d.reading <- struct{}{} // another machine reads
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := d.readAhead(ctx, id) // the start gave up waiting, the reading goes on
	select {
	case <-w.done:
		t.Fatal("the reading ended with the start")
	default:
	}
	d.stopReadAhead(id)
	<-w.done
	if w.pagesRead() != 0 {
		t.Errorf("read %d pages after the stop", w.pagesRead())
	}
}

func TestANoteForgetsWhatNoWakeReads(t *testing.T) {
	const old, updated = 20 << 20 / pageBytes, 60 << 20 / pageBytes
	oldVersion, newVersion := pageRange{0, old}, pageRange{100000, 100000 + updated}
	note := wakeNote{Files: map[string][]pageRange{"home": {oldVersion}}}
	for range trialShare + 1 {
		// The host has nothing in memory, and the VM reads the new version.
		w := &wakeReads{files: []string{"home"}, note: note, before: map[string][]pageRange{}, read: map[string][]pageRange{}}
		w.read["home"] = w.wanted("home")
		now := mergePages(append(slices.Clone(w.read["home"]), newVersion), 0)
		var ok bool
		if note, ok = w.next(map[string][]pageRange{"home": now}); !ok {
			t.Fatal("the note was not taken")
		}
	}
	if got := note.Files["home"]; !slices.Equal(got, []pageRange{newVersion}) || note.Trials != 0 {
		t.Errorf("noted %v with %d trials left, want only %v", got, note.Trials, newVersion)
	}

	w := &wakeReads{files: []string{"home"}, note: note}
	if _, ok := w.next(map[string][]pageRange{"home": {{0, 2 * maxNotePages}}}); ok {
		t.Error("a wake that read far more than a harness was noted")
	}
}
