//go:build linux

package firecracker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/gempir/agenthold/internal/sandbox"
)

// A guest that boots and starts its harness reads 200 to 300 MB in a few
// thousand places of its disks. When the host has none of it in memory and
// keeps it on a hard disk, that is a seek each, one after the other: up to half
// a minute until the harness answers. But it is nearly the same at every wake.
// So the driver notes which pages a wake brought into the host's page cache
// (from mincore, not from the guest), and the next wake reads those that are
// missing in the order they are on disk. The VM starts when what is left takes
// about as long as its boot. Starting it earlier is slower: its own reads then
// send the disk back and forth between the two.
//
// This only fills the page cache. Whatever goes wrong here, the VM reads what
// it needs itself, as it does without a note.

const (
	wakeNoteName = "readahead.json"
	// noteAfter is how long after its start a VM's pages are noted: past the
	// start of its harness, not far into what the agent does then.
	noteAfter = 20 * time.Second
	// holdLimit is the longest a start waits here, for everything together:
	// other machines' reading, looking at the page cache, and its own reading.
	holdLimit = 10 * time.Second
	// scanLimit is the longest a wake looks for what is in memory before it.
	// Without that nothing is noted.
	scanLimit = 50 * time.Millisecond
	// noteLimit is the same for making the note, when nobody waits for it.
	noteLimit = 5 * time.Second
	// bootTime is how long a VM boots until it starts its harness, reading
	// nothing but its boot files.
	bootTime = 600 * time.Millisecond
	// readLimit ends the reading whatever is left of it.
	readLimit = time.Minute
	// readGap joins ranges this many pages apart (512 KiB): reading a gap on
	// takes a hard disk less time than another seek.
	readGap = 128
	// maxNotePages bounds a note (1280 MiB): three harnesses, read whole, and
	// what a boot reads. That can take a hard disk a little longer than
	// holdLimit; the VM then starts while the last of it is read.
	maxNotePages = 1280 << 20 / pageBytes
	// maxWakePages bounds what a wake adds to its note (768 MiB): about what
	// three harnesses read. One that read more did something else as well, and
	// is not noted.
	maxWakePages = 768 << 20 / pageBytes
	// trialPagesFrom is how much new a wake must have read for the note to be
	// checked for what is not used anymore (32 MiB).
	trialPagesFrom = 32 << 20 / pageBytes
	// usualPages is about the most a harness reads (320 MiB). A first note of
	// more has something else in it, and is checked as well.
	usualPages = 320 << 20 / pageBytes
	// readChunk is what is read at once. A disk serves the VMs that run in
	// between, one request each: with larger ones here they would get less of it
	// than next to a wake that reads by itself.
	readChunk = 256 << 10
)

// wakeNote is what the last wakes of a machine read of its files, by path.
type wakeNote struct {
	// Trials: after a wake read much that was not noted, this many wakes each
	// leave out a part of the note. What of it nobody asks for is forgotten.
	Trials int `json:"trials,omitempty"`
	// Renewed: the harness has a new version, which was installed since the last
	// wake (HarnessInstalled), or probably, as that wake read so much that was not
	// noted. The next wake adds what else is needed.
	Renewed bool                   `json:"renewed,omitempty"`
	Files   map[string][]pageRange `json:"files"`
}

// MarshalJSON writes a range as [from, to].
func (r pageRange) MarshalJSON() ([]byte, error) { return json.Marshal([2]int64{r.from, r.to}) }

// UnmarshalJSON reads what MarshalJSON writes.
func (r *pageRange) UnmarshalJSON(b []byte) error {
	var v [2]int64
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	if v[0] < 0 || v[1] < v[0] {
		return fmt.Errorf("invalid page range %v", v)
	}
	r.from, r.to = v[0], v[1]
	return nil
}

// wakeReads is the reading ahead of one start.
type wakeReads struct {
	id     sandbox.ID
	files  []string
	note   wakeNote
	done   chan struct{} // closed when nothing is read anymore
	cancel context.CancelFunc

	mu sync.Mutex
	// before is what was in memory at the start (nil: not known, so this wake
	// cannot be noted), read what this read since.
	before map[string][]pageRange
	read   map[string][]pageRange
	// launched: the VM may run, so what is in memory is not from before it.
	launched bool
	// cheapSeeks: the disk seeks faster than it reads readGap.
	cheapSeeks bool
	// updated: a harness version is or was installed since (HarnessInstalling),
	// placed: and is in the note (HarnessInstalled). Guarded by lockNote.
	updated, placed bool
}

// readAhead reads what id's last wake read, and returns when the VM can start:
// the rest is in memory by the time it needs it, or holdLimit is over. All of
// it happens in the background, so that no slow disk can hold a start longer.
// Without the driver lock held.
func (d *Driver) readAhead(ctx context.Context, id sandbox.ID) *wakeReads {
	if d.nonRotational {
		return nil
	}
	hold := time.NewTimer(holdLimit)
	defer hold.Stop()
	d.stopReadAhead(id)
	// Reading goes on after the start, until the machine stops.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readLimit)
	w := &wakeReads{id: id, read: map[string][]pageRange{}, done: make(chan struct{}), cancel: cancel}
	d.reads.Store(id, w)
	canStart := make(chan struct{})
	go func() {
		start := sync.OnceFunc(func() { close(canStart) })
		defer cancel()
		defer close(w.done)
		defer start()
		d.readWake(rctx, w, start)
	}()
	select {
	case <-canStart:
	case <-hold.C:
	case <-ctx.Done():
	}
	w.mu.Lock()
	w.launched = true
	w.mu.Unlock()
	return w
}

// readWake does the work of readAhead, and calls start when the VM can start.
func (d *Driver) readWake(ctx context.Context, w *wakeReads, start func()) {
	if !validID(string(w.id)) || os.Getpagesize() != pageBytes {
		return
	}
	m, alive := d.wakeManifest(w.id)
	if m == nil || alive {
		return
	}
	if _, err := os.Stat(filepath.Join(d.snapDir(w.id), snapshotManifest)); err == nil {
		return // resumes: it reads its memory instead
	}
	// In the order a wake needs them.
	w.files = []string{d.initrd, d.cfg.KernelPath, m.BaseImagePath, filepath.Join(d.dir(w.id), "overlay.ext4"), filepath.Join(d.dir(w.id), "home.ext4")}
	for _, l := range d.activeLayers(m) {
		w.files = append(w.files, l.Path)
	}
	w.note = d.readWakeNote(w.id)
	plan, pages := w.plan(ctx)
	if pages == 0 && len(w.note.Files) > 0 {
		return // everything still is in memory: nothing to read or note
	}
	sctx, cancel := context.WithTimeout(ctx, scanLimit)
	before, err := residentFiles(sctx, w.files)
	cancel()
	if err != nil {
		d.cfg.Log.Debug("a wake is not noted", "sandbox", w.id, "err", err)
	} else {
		w.mu.Lock()
		if !w.launched {
			w.before = before
		}
		w.mu.Unlock()
	}
	if pages == 0 {
		return
	}
	began := time.Now()
	d.readPlan(ctx, w, plan, pages, start)
	d.cfg.Log.Info("read ahead of a wake", "sandbox", w.id, "missingMib", pages*pageBytes>>20, "readMib", w.pagesRead()*pageBytes>>20, "took", time.Since(began))
}

// wakeManifest reads id's manifest, and whether its VM runs. Unlike load it
// needs no driver lock, as it changes nothing. Nil: there is none.
func (d *Driver) wakeManifest(id sandbox.ID) (m *manifest, alive bool) {
	data, err := os.ReadFile(filepath.Join(d.dir(id), "state.json"))
	if err != nil {
		return nil, false
	}
	m = &manifest{}
	if json.Unmarshal(data, m) != nil {
		return nil, false
	}
	if alive, err = d.running(m); err != nil {
		return nil, false
	}
	return m, alive
}

// stopReadAhead ends the reading for a machine that stops or starts again, and
// its wake is not noted anymore.
func (d *Driver) stopReadAhead(id sandbox.ID) {
	if w, ok := d.reads.LoadAndDelete(id); ok {
		w.(*wakeReads).cancel()
	}
}

func (d *Driver) wakeNotePath(id sandbox.ID) string { return filepath.Join(d.dir(id), wakeNoteName) }

// wanted is what this wake reads of file: the note, but for the pages on trial.
func (w *wakeReads) wanted(file string) []pageRange {
	rs := mergePages(w.note.Files[file], 0)
	return withoutPages(rs, trialPages(rs, w.note.Trials))
}

// bootFiles is how many of a wake's files the VM needs to boot: the first ones,
// up to its overlay.
const bootFiles = 4

// plan lists the ranges to read of each file, and counts the noted pages that
// are missing.
func (w *wakeReads) plan(ctx context.Context) (plan [][]pageRange, missing int64) {
	plan = make([][]pageRange, len(w.files))
	for i, path := range w.files {
		want := w.wanted(path)
		if len(want) == 0 {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		if st, err := f.Stat(); err == nil {
			want = commonPages(want, []pageRange{{0, (st.Size() + pageBytes - 1) / pageBytes}})
		}
		if have, err := residentIn(ctx, f, mergePages(want, readGap)); err == nil {
			rs := withoutPages(want, have)
			missing += countPages(rs)
			plan[i] = mergePages(rs, readGap)
		}
		_ = f.Close()
	}
	return plan, missing
}

// readPlan reads the plan into the page cache, and calls start when the VM can
// start. Machines read one at a time: together they would only make the disk
// seek, and the later ones find what they share with the first in memory. The
// one with the least left goes first, so none waits for more than it reads.
func (d *Driver) readPlan(ctx context.Context, w *wakeReads, plan [][]pageRange, pages int64, start func()) {
	if !d.fit(plan, pages) {
		return
	}
	// Costs are in pages, a seek counting as readGap of them.
	var left, done int64
	for _, rs := range plan {
		left += countPages(rs) + int64(len(rs))*readGap
	}
	if !d.reading.take(ctx, left) {
		return
	}
	mine := true
	defer func() {
		if mine {
			d.reading.done()
		}
	}()
	var spent time.Duration
	// What a range's first chunk takes, and each after it, while no VM reads.
	var first, rest struct{ took, n time.Duration }
	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.cheapSeeks = first.n > 0 && rest.n > 0 && first.took/first.n < rest.took/rest.n*(1+readGap*pageBytes/readChunk)
	}()
	buf := make([]byte, readChunk)
	for i, path := range w.files {
		if len(plan[i]) == 0 {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		// Without the kernel's own read-ahead: it goes past the ranges, and the
		// note would take that for something the VM read, and grow.
		_ = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_RANDOM)
		for _, r := range plan[i] {
			// Another machine may have read it since.
			if have, err := residentIn(ctx, f, []pageRange{r}); err == nil && countPages(have) == r.to-r.from {
				left -= r.to - r.from + readGap
				continue
			}
			if i >= bootFiles && done > 0 && spent*time.Duration(left) <= bootTime*time.Duration(done) {
				start()
			}
			w.mu.Lock()
			w.read[path] = append(w.read[path], r)
			alone := !w.launched
			w.mu.Unlock()
			for from := r.from; from < r.to; from += readChunk / pageBytes {
				if mine = d.reading.pass(ctx, left); !mine || ctx.Err() != nil {
					_ = f.Close()
					return
				}
				n := min(r.to-from, readChunk/pageBytes)
				began := time.Now()
				// An error is the end of the file, or the VM will run into it.
				_, _ = f.ReadAt(buf[:n*pageBytes], from*pageBytes)
				took := time.Since(began)
				spent += took
				if at := &rest; alone {
					if from == r.from {
						at = &first
					}
					at.took, at.n = at.took+took, at.n+1
				}
				left, done = left-n, done+n
			}
			left, done = left-readGap, done+readGap
		}
		_ = f.Close()
	}
}

func (w *wakeReads) pagesRead() (n int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, rs := range w.read {
		n += countPages(rs)
	}
	return n
}

// noteLater notes the pages of this wake once the VM's harness has started, if
// that VM still runs then: a stop or another start takes w out of d.reads.
func (d *Driver) noteLater(w *wakeReads) {
	if w == nil {
		return
	}
	current := func() bool {
		now, ok := d.reads.Load(w.id)
		return ok && now == w
	}
	time.AfterFunc(noteAfter, func() {
		<-w.done
		defer d.reads.CompareAndDelete(w.id, w)
		if _, alive := d.wakeManifest(w.id); !alive || !current() || w.before == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), noteLimit)
		defer cancel()
		now, err := residentFiles(ctx, w.files)
		if err == nil && current() {
			err = d.writeWakeNote(w, now)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			d.cfg.Log.Warn("note what a wake read", "sandbox", w.id, "err", err)
		}
	})
}

// writeWakeNote notes the wake w, with now in memory.
func (d *Driver) writeWakeNote(w *wakeReads, now map[string][]pageRange) error {
	defer d.lockNote(w.id)()
	next, ok := w.next(now)
	if !ok || w.updated {
		return nil
	}
	if len(next.Files) == 0 {
		return os.Remove(d.wakeNotePath(w.id))
	}
	return d.replaceWakeNote(w.id, next)
}

// readWakeNote reads id's note, an empty one if there is none.
func (d *Driver) readWakeNote(id sandbox.ID) (n wakeNote) {
	if data, err := os.ReadFile(d.wakeNotePath(id)); err == nil && json.Unmarshal(data, &n) != nil {
		return wakeNote{}
	}
	return n
}

func (d *Driver) replaceWakeNote(id sandbox.ID, n wakeNote) error {
	data, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return atomicWrite(d.wakeNotePath(id), data, 0o600)
}

// HarnessInstalling implements sandbox.HarnessNoter: from now on, what is in
// memory is not what id's wake read. A wake that waits for its note is not noted
// anymore, or right now if there is no note yet.
func (d *Driver) HarnessInstalling(ctx context.Context, id sandbox.ID) error {
	defer d.lockNote(id)()
	v, ok := d.reads.Load(id)
	if !ok {
		return nil
	}
	w := v.(*wakeReads)
	defer func() { w.updated = true }()
	select {
	case <-w.done:
	default:
		return nil // still reads, so there is a note
	}
	if w.updated || w.before == nil || len(w.note.Files) > 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, noteLimit)
	defer cancel()
	now, err := residentFiles(ctx, w.files)
	if err != nil {
		return err
	}
	if next, ok := w.next(now); ok && len(next.Files) > 0 {
		return d.replaceWakeNote(id, next)
	}
	return nil
}

// HarnessInstalled implements sandbox.HarnessNoter: the next wake reads all of
// the harness's new program, in place of what the last one read of the old. What
// a harness needs of it nobody knows before that wake, as the installation leaves
// the whole program in the page cache. But reading it in one go takes a hard
// disk about as long as reading only the used half in pieces, so all of it stays
// noted. Where seeks are cheap, trials then find what is not used (next).
//
// The guest says where the program is. At worst its own next wakes read up to
// maxHarnessCost of its own home disk for nothing.
//
// Without a program it can read, the wake is noted as if nothing was installed.
func (d *Driver) HarnessInstalled(_ context.Context, id sandbox.ID, p sandbox.HarnessPages) error {
	if !validID(string(id)) {
		return fmt.Errorf("invalid sandbox id %q", id)
	}
	defer d.lockNote(id)()
	noted, err := d.noteHarness(id, p)
	if v, ok := d.reads.Load(id); ok {
		w := v.(*wakeReads)
		w.placed = w.placed || noted
		w.updated = w.placed
	}
	return err
}

// lockNote locks id's note, and returns how to unlock it.
func (d *Driver) lockNote(id sandbox.ID) func() {
	v, _ := d.noteLocks.LoadOrStore(id, &sync.Mutex{})
	v.(*sync.Mutex).Lock()
	return v.(*sync.Mutex).Unlock
}

// noteHarness puts the program p into id's note, which is locked. False: it did
// not.
func (d *Driver) noteHarness(id sandbox.ID, p sandbox.HarnessPages) (bool, error) {
	added, err1 := guestPages(p.New)
	old, err2 := guestPages(p.Old)
	oldLayer, err3 := guestPages(p.OldLayer)
	if err := errors.Join(err1, err2, err3); err != nil {
		return false, err
	}
	if len(added) == 0 {
		return false, nil
	}
	read := mergePages(added, readGap)
	if cost := countPages(read) + int64(len(read))*readGap; cost > maxHarnessCost {
		return false, fmt.Errorf("the program is scattered: reading it costs as much as %d pages", cost)
	}
	m, _ := d.wakeManifest(id)
	if m == nil {
		return false, sandbox.ErrNotFound
	}
	home := filepath.Join(d.dir(id), "home.ext4")
	note := d.readWakeNote(id)
	noted := mergePages(note.Files[home], 0)
	if !note.Renewed && countPages(commonPages(added, noted)) > countPages(added)/4 {
		return false, nil // from a wake with this version
	}
	if note.Files == nil {
		note.Files = map[string][]pageRange{}
	}
	note.Trials, note.Renewed = 0, true
	note.Files[home] = mergePages(append(withoutPages(noted, old), added...), 0)
	for _, l := range d.activeLayers(m) {
		note.Files[l.Path] = withoutPages(mergePages(note.Files[l.Path], 0), oldLayer)
	}
	var total int64
	for _, rs := range note.Files {
		total += countPages(rs)
	}
	if total > maxNotePages {
		// More harnesses than fit: this one is the next to run.
		note.Files[home] = added
		for _, l := range d.activeLayers(m) {
			delete(note.Files, l.Path)
		}
	}
	if err := d.replaceWakeNote(id, note); err != nil {
		return false, err
	}
	return true, nil
}

// maxHarnessCost bounds what reading a program whole may cost, in pages, with
// the gaps that are read and a seek as readGap (800 MiB, 5 to 6 s on a hard
// disk). A harness that reads what it needs by itself takes twice that.
const maxHarnessCost = 800 << 20 / pageBytes

// guestPages are page ranges that a guest reported, merged. That they are
// within the file is up to who reads them (plan).
func guestPages(rs [][2]int64) ([]pageRange, error) {
	if len(rs) > maxNotePages {
		return nil, fmt.Errorf("%d page ranges", len(rs))
	}
	out := make([]pageRange, 0, len(rs))
	for _, r := range rs {
		if r[0] < 0 || r[1] <= r[0] || r[1] > math.MaxInt64/pageBytes {
			return nil, fmt.Errorf("invalid page range %v", r)
		}
		out = append(out, pageRange{r[0], r[1]})
	}
	if out = mergePages(out, 0); countPages(out) > maxNotePages {
		return nil, errors.New("more pages than a note takes")
	}
	return out, nil
}

// next is the new note when now is in memory: what the VM brought in itself,
// and what of the old note is still there. Pages on trial that nobody asked for
// are not. False: keep the old note.
func (w *wakeReads) next(now map[string][]pageRange) (wakeNote, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	next := wakeNote{Trials: max(w.note.Trials-1, 0), Files: map[string][]pageRange{}}
	news := wakeNote{Renewed: true, Files: map[string][]pageRange{}}
	var noted, fresh, total int64
	for _, f := range w.files {
		old := mergePages(w.note.Files[f], 0)
		brought := withoutPages(withoutPages(now[f], w.before[f]), mergePages(w.read[f], 0))
		noted += countPages(old)
		fresh += countPages(withoutPages(brought, old))
		if len(brought) > 0 {
			news.Files[f] = brought
		}
		if rs := mergePages(append(slices.Clone(brought), commonPages(old, now[f])...), 0); len(rs) > 0 {
			next.Files[f] = rs
			total += countPages(rs)
		}
	}
	switch {
	case fresh > maxWakePages:
		return next, false
	case noted > 0 && !w.note.Renewed && fresh > noted/2:
		return news, true
	case total > maxNotePages:
		return wakeNote{}, true // start over
	case noted == 0 && total > usualPages, noted > 0 && !w.note.Renewed && fresh > trialPagesFrom,
		// A whole program (HarnessInstalled). With slow seeks, the trials cost
		// more than reading all of it.
		w.note.Renewed && w.cheapSeeks:
		next.Trials = trialShare
	}
	return next, true
}

// fit cuts the end off a plan of so many pages that the host has no memory for.
// The VM about to start takes a few times as much as one harness, and on a host
// short of memory that pushes the pages out again before they are used, so that
// all is read twice. False: nothing is left.
func (d *Driver) fit(plan [][]pageRange, pages int64) bool {
	room := d.roomFor()
	if pages <= room {
		return true
	}
	if room < minRoom {
		return false
	}
	for i, rs := range plan {
		plan[i] = nil
		for _, r := range rs {
			if r.to = min(r.to, r.from+room); r.from < r.to {
				plan[i] = append(plan[i], r)
				room -= r.to - r.from
			}
		}
	}
	return true
}

// minRoom is the memory from which on a part is worth reading (256 MiB).
const minRoom = 256 << 20 / pageBytes

// roomFor is how many pages the host has the memory to read ahead.
func (d *Driver) roomFor() int64 {
	b, err := os.ReadFile(filepath.Join(hostRoot, "proc/meminfo"))
	if err != nil {
		return 0
	}
	for line := range strings.Lines(string(b)) {
		var kb int64
		if n, _ := fmt.Sscanf(line, "MemAvailable: %d kB", &kb); n == 1 {
			return kb / 4 << 10 / pageBytes
		}
	}
	return 0
}

// isNonRotationalDir reports whether path lives on a block device whose
// kernel queue/rotational attribute is "0" (SSD/NVMe). On non-rotational media,
// HDD sequential readahead wastes host page cache and mincore CPU for no gain.
func isNonRotationalDir(path string) bool {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return false
	}
	major := unix.Major(st.Dev)
	minor := unix.Minor(st.Dev)
	if major == 0 {
		return false // virtual fs (tmpfs, overlay, etc.)
	}
	sysDev := filepath.Join(hostRoot, "sys/dev/block", fmt.Sprintf("%d:%d", major, minor))
	for _, rel := range []string{"queue/rotational", "../queue/rotational"} {
		if b, err := os.ReadFile(filepath.Join(sysDev, rel)); err == nil {
			return strings.TrimSpace(string(b)) == "0"
		}
	}
	return false
}

// residentFiles lists the pages of the files that are in the page cache.
func residentFiles(ctx context.Context, files []string) (map[string][]pageRange, error) {
	out := map[string][]pageRange{}
	for _, path := range files {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		out[path], err = residentIn(ctx, f, []pageRange{{0, math.MaxInt64}})
		_ = f.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// residentIn lists the pages of f within rs that are in the page cache. It only
// looks at memory: the file's map on disk, which finding its holes would need,
// can be thousands of seeks for a large home.
func residentIn(ctx context.Context, f *os.File, rs []pageRange) ([]pageRange, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	pages := (st.Size() + pageBytes - 1) / pageBytes
	const window = 64 << 20 / pageBytes
	var vec []byte
	var out []pageRange
	for _, r := range rs {
		for from := r.from; from < min(r.to, pages); from += window {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			n := min(window, min(r.to, pages)-from)
			// Most of a large disk is not in memory: cachestat (Linux 6.5) says so
			// at once. Where it is missing or refuses, mincore looks at each page.
			var stat unix.Cachestat_t
			if unix.Cachestat(uint(f.Fd()), &unix.CachestatRange{Off: uint64(from * pageBytes), Len: uint64(n * pageBytes)}, &stat, 0) == nil && stat.Cache == 0 {
				continue
			}
			if vec == nil {
				vec = make([]byte, window)
			}
			mem, err := unix.Mmap(int(f.Fd()), from*pageBytes, int(n*pageBytes), unix.PROT_READ, unix.MAP_SHARED)
			if err != nil {
				return nil, err
			}
			_, _, errno := unix.Syscall(unix.SYS_MINCORE, uintptr(unsafe.Pointer(&mem[0])), uintptr(len(mem)), uintptr(unsafe.Pointer(&vec[0])))
			if err := unix.Munmap(mem); err != nil {
				return nil, err
			}
			if errno != 0 {
				return nil, errno
			}
			for i := range n {
				if vec[i]&1 == 0 {
					continue
				}
				if k := len(out); k > 0 && out[k-1].to == from+i {
					out[k-1].to++
				} else {
					out = append(out, pageRange{from + i, from + i + 1})
				}
			}
		}
	}
	return out, nil
}
