package firecracker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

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
	if rs := resident(t, path); len(rs) > 0 {
		t.Skipf("the page cache of %s cannot be dropped: %v", path, rs)
	}
}

func resident(t *testing.T, path string) []pageRange {
	t.Helper()
	files, err := residentFiles(t.Context(), []string{path})
	if err != nil {
		t.Fatal(err)
	}
	return files[path]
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

// note notes the wake w as noteLater does.
func note(t *testing.T, d *Driver, w *wakeReads) {
	t.Helper()
	now, err := residentFiles(t.Context(), w.files)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.writeWakeNote(w, now); err != nil {
		t.Fatal(err)
	}
}

func TestAWakeReadsAheadWhatTheLastOneRead(t *testing.T) {
	d, id, home := sleeping(t)
	first := d.readAhead(t.Context(), id)
	<-first.done
	if first.pagesRead() != 0 || first.before == nil {
		t.Fatalf("without a note: read %d pages, before %v", first.pagesRead(), first.before)
	}
	used := []pageRange{{10, 20}, {1000, 1100}}
	readGuest(t, home, used...)
	note(t, d, first)
	w := d.readAhead(t.Context(), id)
	<-w.done
	if w.pagesRead() != 0 || w.before != nil {
		t.Errorf("everything is in memory: read %d pages, before %v", w.pagesRead(), w.before)
	}

	drop(t, home)
	w = d.readAhead(t.Context(), id)
	<-w.done
	if got := resident(t, home); !slices.Equal(got, used) {
		t.Errorf("in memory: %v, want %v", got, used)
	}
	note(t, d, w)
	var n wakeNote
	data, err := os.ReadFile(d.wakeNotePath(id))
	if err != nil || json.Unmarshal(data, &n) != nil || !slices.Equal(n.Files[home], used) {
		t.Errorf("the note changed to %s, %v", data, err)
	}
}

func TestAnUnusableNoteIsIgnored(t *testing.T) {
	d, id, home := sleeping(t)
	for _, note := range []string{"", "{", `{"files":{"` + home + `":[[5,1]]}}`, `{"files":{"` + home + `":[[-1,1]]}}`} {
		if err := os.WriteFile(d.wakeNotePath(id), []byte(note), 0o600); err != nil {
			t.Fatal(err)
		}
		w := d.readAhead(t.Context(), id)
		<-w.done
		if w.pagesRead() != 0 || w.before == nil {
			t.Errorf("note %q: read %d pages, before %v", note, w.pagesRead(), w.before)
		}
	}
	// Past the end of the file, as after a smaller disk took its place.
	if err := os.WriteFile(d.wakeNotePath(id), []byte(`{"files":{"`+home+`":[[1990,900000000]]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w := d.readAhead(t.Context(), id)
	<-w.done
	if w.pagesRead() != 10 {
		t.Errorf("read %d pages, want the last 10", w.pagesRead())
	}
}

func TestStoppingEndsTheReading(t *testing.T) {
	d, id, home := sleeping(t)
	if err := os.WriteFile(d.wakeNotePath(id), []byte(`{"files":{"`+home+`":[[0,2000]]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	d.reading.take(t.Context(), 0) // another machine reads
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

func TestOnlyTheVMAWakeStartedIsNoted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d, id, home := sleeping(t)
		// This process stands in for the VM.
		start, _, err := procIdentity(os.Getpid())
		if err != nil {
			t.Fatal(err)
		}
		run := func() {
			w := d.readAhead(t.Context(), id)
			<-w.done
			readGuest(t, home, pageRange{10, 20})
			data, err := json.Marshal(manifest{BaseImagePath: w.files[2], Process: process{PID: os.Getpid(), StartTime: start}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(d.dir(id), "state.json"), data, 0o600); err != nil {
				t.Fatal(err)
			}
			d.noteLater(w)
		}
		noted := func() bool {
			_, err := os.Stat(d.wakeNotePath(id))
			return err == nil
		}
		stopped, err := os.ReadFile(filepath.Join(d.dir(id), "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		run()
		time.Sleep(noteAfter / 2)
		d.stopReadAhead(id) // the machine stops, and starts again
		drop(t, home)
		if err := os.WriteFile(filepath.Join(d.dir(id), "state.json"), stopped, 0o600); err != nil {
			t.Fatal(err)
		}
		run()
		time.Sleep(noteAfter * 3 / 4) // the first timer ran, the VM is another one
		synctest.Wait()
		if noted() {
			t.Error("the first wake's timer noted the second VM")
		}
		time.Sleep(noteAfter / 2)
		synctest.Wait()
		if !noted() {
			t.Error("the second wake was not noted")
		}
	})
}

// wakes is the note after n more wakes that use pages of one file, on a host
// that has nothing in memory.
func wakes(t *testing.T, note wakeNote, n int, pages ...pageRange) wakeNote {
	t.Helper()
	for range n {
		w := &wakeReads{files: []string{"home"}, note: note, read: map[string][]pageRange{}}
		w.read["home"] = w.wanted("home")
		now := mergePages(append(slices.Clone(w.read["home"]), pages...), 0)
		var ok bool
		if note, ok = w.next(map[string][]pageRange{"home": now}); !ok {
			t.Fatal("the note was not taken")
		}
	}
	return note
}

func TestANoteForgetsWhatNoWakeReads(t *testing.T) {
	const mib = 1 << 20 / pageBytes
	shared, version, updated, work := pageRange{0, 60 * mib}, pageRange{100 * mib, 240 * mib}, pageRange{300 * mib, 440 * mib}, pageRange{500 * mib, 540 * mib}
	noted := func(when string, note wakeNote, want ...pageRange) {
		t.Helper()
		if got := note.Files["home"]; !slices.Equal(got, want) || note.Trials != 0 {
			t.Errorf("%s: noted %v with %d trials left, want %v", when, got, note.Trials, want)
		}
	}
	first := wakes(t, wakeNote{}, 1, shared, version)
	noted("first wake", first, shared, version)

	after := wakes(t, first, 1, shared, updated)
	noted("first wake after an update", after, updated)
	after = wakes(t, after, 1, shared, updated)
	noted("second wake after an update", after, shared, updated)
	noted("third wake after an update", wakes(t, after, 1, shared, updated), shared, updated)

	// A new version of which only the place is known stays noted whole.
	whole := pageRange{300 * mib, 600 * mib}
	placed := wakeNote{Renewed: true, Files: map[string][]pageRange{"home": {whole}}}
	noted("after a new version", wakes(t, placed, 2, shared, updated), shared, whole)

	// Unless the disk seeks fast: then trials find what is used of it.
	w := &wakeReads{files: []string{"home"}, note: placed, cheapSeeks: true, read: map[string][]pageRange{"home": {whole}}}
	trimmed, _ := w.next(map[string][]pageRange{"home": {shared, whole}})
	if trimmed.Trials != trialShare {
		t.Errorf("%d trials after a new version on a fast disk", trimmed.Trials)
	}
	noted("after a new version and the trials", wakes(t, trimmed, trialShare, shared, updated), shared, updated)

	// Something the agent read once, as a part of its work.
	after = wakes(t, first, 1, shared, version, work)
	if after.Trials != trialShare {
		t.Errorf("%d trials after a wake that read more", after.Trials)
	}
	noted("after the trials", wakes(t, after, trialShare, shared, version), shared, version)

	w = &wakeReads{files: []string{"home"}, note: first}
	if _, ok := w.next(map[string][]pageRange{"home": {{0, 2 * maxNotePages}}}); ok {
		t.Error("a wake that read far more than a harness was noted")
	}
}

func TestANewHarnessVersionIsReadWhole(t *testing.T) {
	d, id, home := sleeping(t)
	layer := filepath.Join(t.TempDir(), "layer")
	uncached(t, layer, 300)
	d.cfg.DefaultLayers = []LayerFile{{Path: layer}}
	noted := func() (n wakeNote) {
		t.Helper()
		data, err := os.ReadFile(d.wakeNotePath(id))
		if err != nil || json.Unmarshal(data, &n) != nil {
			t.Fatalf("no note: %s, %v", data, err)
		}
		return n
	}
	update := sandbox.HarnessPages{New: [][2]int64{{1500, 1600}, {1000, 1500}}, Old: [][2]int64{{500, 700}}, OldLayer: [][2]int64{{100, 200}}}
	want := []pageRange{{0, 10}, {1000, 1600}}

	// The machine is awake, and its wake was noted.
	if err := d.replaceWakeNote(id, wakeNote{Trials: 3, Files: map[string][]pageRange{home: {{0, 10}, {550, 600}}, layer: {{90, 120}}}}); err != nil {
		t.Fatal(err)
	}
	if err := d.HarnessInstalled(t.Context(), id, update); err != nil {
		t.Fatal(err)
	}
	n := noted()
	if !slices.Equal(n.Files[home], want) || !slices.Equal(n.Files[layer], []pageRange{{90, 100}}) || !n.Renewed || n.Trials != 0 {
		t.Errorf("after an update: %+v", n)
	}
	w := d.readAhead(t.Context(), id)
	<-w.done
	if got := resident(t, home); !slices.Equal(got, want) {
		t.Errorf("the next wake read %v, want %v", got, want)
	}
	drop(t, home)

	// That version is noted already: what is known of it stays.
	learned := wakeNote{Files: map[string][]pageRange{home: {{1000, 1300}}}}
	if err := d.replaceWakeNote(id, learned); err != nil {
		t.Fatal(err)
	}
	if err := d.HarnessInstalled(t.Context(), id, update); err != nil {
		t.Fatal(err)
	}
	if n = noted(); !slices.Equal(n.Files[home], learned.Files[home]) || n.Renewed {
		t.Errorf("noted a known version again: %+v", n)
	}

	// What a guest must not get: anything but a bounded number of pages.
	many := make([][2]int64, maxHarnessCost/readGap) // a seek each
	for i := range many {
		many[i] = [2]int64{int64(2 * readGap * i), int64(2*readGap*i + 1)}
	}
	for _, bad := range [][][2]int64{{{-1, 5}}, {{5, 5}}, {{9, 5}}, {{0, 1 << 62}}, {{0, maxNotePages + 1}}, many} {
		if err := d.HarnessInstalled(t.Context(), id, sandbox.HarnessPages{New: bad}); err == nil {
			t.Errorf("accepted %v", bad[0])
		}
	}
	if n = noted(); !slices.Equal(n.Files[home], learned.Files[home]) {
		t.Errorf("a refused report changed the note: %+v", n)
	}
	if err := d.HarnessInstalled(t.Context(), "../a1", update); err == nil {
		t.Error("accepted an invalid id")
	}

	// Over the limit, the new program is what the next wake needs.
	if err := d.replaceWakeNote(id, wakeNote{Files: map[string][]pageRange{home: {{5000, 5000 + maxNotePages}}, layer: {{0, 10}}}}); err != nil {
		t.Fatal(err)
	}
	if err := d.HarnessInstalled(t.Context(), id, update); err != nil {
		t.Fatal(err)
	}
	if n = noted(); !slices.Equal(n.Files[home], []pageRange{{1000, 1600}}) || len(n.Files[layer]) > 0 {
		t.Errorf("over the limit: %+v", n)
	}
}

// The usual case: the wake that starts the harness also installs the update.
func TestAnUpdateDuringTheFirstWake(t *testing.T) {
	d, id, home := sleeping(t)
	w := d.readAhead(t.Context(), id)
	<-w.done
	base := w.files[2]
	readGuest(t, base, pageRange{1, 3})
	readGuest(t, home, pageRange{10, 20})
	if err := d.HarnessInstalling(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	readGuest(t, home, pageRange{0, 2000}) // the installation
	note(t, d, w)                          // 20 s after the start, and it goes on
	if err := d.HarnessInstalled(t.Context(), id, sandbox.HarnessPages{New: [][2]int64{{1000, 1500}}}); err != nil {
		t.Fatal(err)
	}
	note(t, d, w) // or before that
	if err := d.HarnessInstalled(t.Context(), id, sandbox.HarnessPages{}); err != nil {
		t.Fatal(err) // another harness, whose program is not known
	}
	note(t, d, w)
	n := d.readWakeNote(id)
	if !slices.Equal(n.Files[home], []pageRange{{10, 20}, {1000, 1500}}) || !slices.Equal(n.Files[base], []pageRange{{1, 3}}) {
		t.Errorf("noted %+v", n)
	}
}

// Without knowing where the new version is, a wake is noted as ever.
func TestAnUpdateNobodyKnowsThePlaceOf(t *testing.T) {
	d, id, home := sleeping(t)
	if err := d.replaceWakeNote(id, wakeNote{Files: map[string][]pageRange{home: {{0, 10}}}}); err != nil {
		t.Fatal(err)
	}
	w := d.readAhead(t.Context(), id)
	<-w.done
	if err := d.HarnessInstalling(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	readGuest(t, home, pageRange{1000, 1100})
	note(t, d, w)
	if n := d.readWakeNote(id); !slices.Equal(n.Files[home], []pageRange{{0, 10}}) {
		t.Errorf("noted during the installation: %+v", n)
	}
	d.reads.Store(id, w)
	if err := d.HarnessInstalled(t.Context(), id, sandbox.HarnessPages{}); err != nil {
		t.Fatal(err)
	}
	note(t, d, w)
	if n := d.readWakeNote(id); !slices.Equal(n.Files[home], []pageRange{{1000, 1100}}) {
		t.Errorf("after it: %+v", n)
	}
}

func TestAHostShortOfMemoryReadsThePartThatFits(t *testing.T) {
	d := unitDriver(t)
	old := hostRoot
	hostRoot = t.TempDir()
	t.Cleanup(func() { hostRoot = old })
	if err := os.MkdirAll(filepath.Join(hostRoot, "proc"), 0o700); err != nil {
		t.Fatal(err)
	}
	const mib = 1 << 20 / pageBytes
	for _, c := range []struct {
		availableMib int
		want         [][]pageRange // nil: read nothing
	}{
		{4000, [][]pageRange{{{0, 100 * mib}}, {{0, 200 * mib}, {300 * mib, 600 * mib}}}},
		{1600, [][]pageRange{{{0, 100 * mib}}, {{0, 200 * mib}, {300 * mib, 400 * mib}}}},
		{1000, nil},
	} {
		if err := os.WriteFile(filepath.Join(hostRoot, "proc/meminfo"), fmt.Appendf(nil, "MemTotal: 1 kB\nMemAvailable: %d kB\n", c.availableMib<<10), 0o600); err != nil {
			t.Fatal(err)
		}
		plan := [][]pageRange{{{0, 100 * mib}}, {{0, 200 * mib}, {300 * mib, 600 * mib}}}
		if ok := d.fit(plan, 600*mib); ok != (c.want != nil) || ok && !reflect.DeepEqual(plan, c.want) {
			t.Errorf("with %d MiB: %v, %v, want %v", c.availableMib, ok, plan, c.want)
		}
	}
}
