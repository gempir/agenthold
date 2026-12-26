//go:build linux

package firecracker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	// holdLimit is the longest a VM waits for the reading.
	holdLimit = 10 * time.Second
	// bootTime is how long a VM boots until it starts its harness, reading
	// nothing but its boot files.
	bootTime = 600 * time.Millisecond
	// readLimit ends the reading whatever is left of it.
	readLimit = time.Minute
	// readGap joins ranges this many pages apart (512 KiB): reading a gap on
	// takes a hard disk less time than another seek.
	readGap = 128
	// maxNotePages bounds a note (512 MiB). A wake that read more did
	// something else as well, and is not noted.
	maxNotePages = 512 << 20 / pageBytes
	// trialPagesFrom is how much new a wake must have read for the note to be
	// checked for what is not used anymore (32 MiB).
	trialPagesFrom = 32 << 20 / pageBytes
	readChunk      = 1 << 20
)

// wakeNote is what the last wakes of a machine read of its files, by path.
type wakeNote struct {
	// Trials: after a wake read much that was not noted, probably a new version
	// of the harness, this many wakes each leave out a part of the note. What
	// of it nobody asks for is forgotten, such as the old version.
	Trials int                    `json:"trials,omitempty"`
	Files  map[string][]pageRange `json:"files"`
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
	id    sandbox.ID
	files []string
	note  wakeNote
	// before is what was in memory at the start, read what this read since.
	before map[string][]pageRange
	mu     sync.Mutex
	read   map[string][]pageRange
	done   chan struct{} // closed when nothing is read anymore
	cancel context.CancelFunc
}

// readAhead begins to read what id's last wake read, and returns when the VM
// can start: the rest is in memory by the time it needs it, or holdLimit is
// over. Nil: nothing to do or note,
// because everything still is in memory. Without the driver lock held.
func (d *Driver) readAhead(ctx context.Context, id sandbox.ID) *wakeReads {
	if !validID(string(id)) || os.Getpagesize() != pageBytes {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(d.dir(id), "state.json"))
	if err != nil {
		return nil
	}
	var m manifest
	if json.Unmarshal(data, &m) != nil {
		return nil
	}
	if alive, err := d.running(&m); err != nil || alive {
		return nil
	}
	if _, err := os.Stat(filepath.Join(d.snapDir(id), snapshotManifest)); err == nil {
		return nil // resumes: it reads its memory instead
	}
	w := &wakeReads{id: id, read: map[string][]pageRange{}, before: map[string][]pageRange{}, done: make(chan struct{}), cancel: func() {}}
	// In the order a wake needs them.
	w.files = []string{d.initrd, d.cfg.KernelPath, m.BaseImagePath, filepath.Join(d.dir(id), "overlay.ext4"), filepath.Join(d.dir(id), "home.ext4")}
	for _, l := range d.activeLayers(&m) {
		w.files = append(w.files, l.Path)
	}
	if data, err := os.ReadFile(d.wakeNotePath(id)); err == nil && json.Unmarshal(data, &w.note) != nil {
		w.note = wakeNote{}
	}
	missing := w.missing()
	if missing == 0 && len(w.note.Files) > 0 {
		return nil
	}
	for _, f := range w.files {
		if w.before[f], err = residentPages(f); err != nil {
			d.cfg.Log.Debug("read ahead of a wake", "sandbox", id, "file", f, "err", err)
			return nil
		}
	}
	if missing == 0 {
		close(w.done)
		return w
	}
	// Reading goes on after the start, until the machine stops.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readLimit)
	w.cancel = cancel
	d.reads.Store(id, w)
	canStart := make(chan struct{})
	go func() {
		defer close(w.done)
		defer cancel()
		defer d.reads.CompareAndDelete(id, w)
		start := sync.OnceFunc(func() { close(canStart) })
		defer start()
		// One machine at a time: together they would only make the disk seek,
		// and the later ones find what they share with the first in memory.
		select {
		case d.reading <- struct{}{}:
			defer func() { <-d.reading }()
		case <-rctx.Done():
			return
		}
		began := time.Now()
		w.readMissing(rctx, start, d.roomFor)
		d.cfg.Log.Info("read ahead of a wake", "sandbox", id, "missingMib", missing*pageBytes>>20, "readMib", w.pagesRead()*pageBytes>>20, "took", time.Since(began))
	}()
	hold := time.NewTimer(holdLimit)
	defer hold.Stop()
	select {
	case <-canStart:
	case <-hold.C:
	case <-ctx.Done():
	}
	return w
}

// stopReadAhead ends the reading for a machine that stops.
func (d *Driver) stopReadAhead(id sandbox.ID) {
	if w, ok := d.reads.Load(id); ok {
		w.(*wakeReads).cancel()
	}
}

func (d *Driver) wakeNotePath(id sandbox.ID) string { return filepath.Join(d.dir(id), wakeNoteName) }

// wanted is what this wake reads of file: the note, but for the pages on trial.
func (w *wakeReads) wanted(file string) []pageRange {
	rs := mergePages(w.note.Files[file], 0)
	return withoutPages(rs, trialPages(rs, w.note.Trials))
}

// missing counts the noted pages that are not in memory.
func (w *wakeReads) missing() (n int64) {
	for _, f := range w.files {
		want := w.wanted(f)
		if have, err := residentOf(f, want); err == nil {
			n += countPages(want) - countPages(have)
		}
	}
	return n
}

// bootFiles is how many of a wake's files the VM needs to boot: the first ones,
// up to its overlay.
const bootFiles = 4

// readMissing reads the missing noted pages into the page cache, and calls
// start when the VM can start. Nothing is read without roomFor it.
func (w *wakeReads) readMissing(ctx context.Context, start func(), roomFor func(pages int64) bool) {
	plan := make([][]pageRange, len(w.files))
	var pages, left, done int64 // left and done count a seek as readGap pages
	for i, f := range w.files {
		want := w.wanted(f)
		have, err := residentOf(f, want)
		if err != nil {
			continue
		}
		plan[i] = mergePages(withoutPages(want, have), readGap)
		pages += countPages(plan[i])
		left += countPages(plan[i]) + int64(len(plan[i]))*readGap
	}
	if !roomFor(pages) {
		return
	}
	began := time.Now()
	buf := make([]byte, readChunk)
	for i, path := range w.files {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		// Without the kernel's own read-ahead: it goes past the ranges, and the
		// note would take that for something the VM read, and grow.
		_ = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_RANDOM)
		for _, r := range plan[i] {
			if i >= bootFiles && time.Since(began)*time.Duration(left) <= bootTime*time.Duration(done) {
				start()
			}
			w.mu.Lock()
			w.read[path] = append(w.read[path], r)
			w.mu.Unlock()
			for off, end := r.from*pageBytes, r.to*pageBytes; off < end; off += readChunk {
				if ctx.Err() != nil {
					_ = f.Close()
					return
				}
				if _, err := f.ReadAt(buf[:min(end-off, readChunk)], off); err != nil {
					break // past the end, or the VM will run into it itself
				}
			}
			cost := r.to - r.from + readGap
			left, done = left-cost, done+cost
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
// the VM still runs then.
func (d *Driver) noteLater(w *wakeReads) {
	time.AfterFunc(noteAfter, func() {
		<-w.done
		data, err := os.ReadFile(filepath.Join(d.dir(w.id), "state.json"))
		var m manifest
		if err != nil || json.Unmarshal(data, &m) != nil {
			return
		}
		if alive, err := d.running(&m); err != nil || !alive {
			return
		}
		if err := d.writeWakeNote(w); err != nil && !errors.Is(err, os.ErrNotExist) {
			d.cfg.Log.Warn("note what a wake read", "sandbox", w.id, "err", err)
		}
	})
}

func (d *Driver) writeWakeNote(w *wakeReads) error {
	now := map[string][]pageRange{}
	for _, f := range w.files {
		rs, err := residentPages(f)
		if err != nil {
			return err
		}
		now[f] = rs
	}
	next, ok := w.next(now)
	if !ok {
		return nil
	}
	if len(next.Files) == 0 {
		return os.Remove(d.wakeNotePath(w.id))
	}
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	return atomicWrite(d.wakeNotePath(w.id), data, 0o600)
}

// next is the new note when now is in memory: what the VM brought in itself,
// and what of the old note is still there. Pages on trial that nobody asked for
// are not. False: keep the old note.
func (w *wakeReads) next(now map[string][]pageRange) (wakeNote, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	next := wakeNote{Trials: max(w.note.Trials-1, 0), Files: map[string][]pageRange{}}
	var fresh, total int64
	for _, f := range w.files {
		old := mergePages(w.note.Files[f], 0)
		brought := withoutPages(withoutPages(now[f], w.before[f]), mergePages(w.read[f], 0))
		fresh += countPages(withoutPages(brought, old))
		if rs := mergePages(append(brought, commonPages(old, now[f])...), 0); len(rs) > 0 {
			next.Files[f] = rs
			total += countPages(rs)
		}
	}
	if fresh > maxNotePages {
		return next, false
	}
	if total > maxNotePages {
		return wakeNote{}, true // start over
	}
	if len(w.note.Files) > 0 && fresh > trialPagesFrom {
		next.Trials = trialShare
	}
	return next, true
}

// roomFor reports whether the host has the memory to read pages ahead. The VM
// about to start takes a few times as much, and on a host short of memory that
// pushes them out again before they are used, so that all is read twice.
func (d *Driver) roomFor(pages int64) bool {
	b, err := os.ReadFile(filepath.Join(hostRoot, "proc/meminfo"))
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(b)) {
		var kb int64
		if n, _ := fmt.Sscanf(line, "MemAvailable: %d kB", &kb); n == 1 {
			return pages*pageBytes>>10 <= kb/4
		}
	}
	return false
}

// residentPages lists the pages of the file at path that are in the page cache.
func residentPages(path string) ([]pageRange, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// Machine disks are sparse and can be far larger than what is in them.
	var data []pageRange
	for off := int64(0); ; {
		from, err := unix.Seek(int(f.Fd()), off, unix.SEEK_DATA)
		if errors.Is(err, unix.ENXIO) {
			break
		}
		if err != nil {
			return nil, err
		}
		if off, err = unix.Seek(int(f.Fd()), from, unix.SEEK_HOLE); err != nil {
			return nil, err
		}
		data = append(data, pageRange{from / pageBytes, (off + pageBytes - 1) / pageBytes})
	}
	return residentIn(f, mergePages(data, 0))
}

// residentOf lists the pages within rs of the file at path that are in the page cache.
func residentOf(path string, rs []pageRange) ([]pageRange, error) {
	if len(rs) == 0 {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	have, err := residentIn(f, mergePages(rs, readGap))
	return commonPages(have, rs), err
}

func residentIn(f *os.File, rs []pageRange) ([]pageRange, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	pages := (st.Size() + pageBytes - 1) / pageBytes
	const window = 64 << 20 / pageBytes
	vec := make([]byte, window)
	var out []pageRange
	for _, r := range rs {
		for from := r.from; from < min(r.to, pages); from += window {
			n := min(window, min(r.to, pages)-from)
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
