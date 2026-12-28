package runtimeassets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The base image and the harnesses layer are gigabytes, and hashing them held up every start. So a
// full verification leaves a record next to the image (.<name>.verified) that names the digest it
// had and which file that was: size, mtime, ctime, inode, device and the boot of this host. While
// all of it still matches, a start takes the image as verified, and ImageCheck.Run hashes it again
// once the server is up. Anything else is hashed in full before it is used.
//
// ctime is what makes this safe against copies, restores and edits: no program can set it, so
// every write, replacement, chmod or restored mtime shows. The boot is part of the record because
// what a crash or power loss left on disk is unknown: the first start after a reboot hashes.
// The record is no defence against root, who could always replace the image and its manifest.
const (
	recordFormat = 1
	// checkDelay keeps the background check out of the way of the machines that start right
	// after the server did.
	checkDelay = time.Minute
	// checkRest is how long the background check rests, in multiples of the time it worked.
	checkRest = 3
)

// recordSettle is how long an image must have been unchanged before its verification started to be
// recorded: a later write then has another ctime even on a filesystem that keeps whole or even
// seconds (tests shorten it).
var recordSettle = 3 * time.Second

// fileID says which file, in which state, a verification saw.
type fileID struct {
	Size   int64  `json:"size"`
	Mtime  int64  `json:"mtime"`
	Ctime  int64  `json:"ctime"`
	Inode  uint64 `json:"inode"`
	Device uint64 `json:"device"`
	Boot   string `json:"boot"`
}

type record struct {
	Format int    `json:"format"`
	SHA256 string `json:"sha256"`
	fileID
}

func recordPath(image string) string {
	return filepath.Join(filepath.Dir(image), "."+filepath.Base(image)+".verified")
}

// recorded reports whether the image at path is the very file a full verification found to be want.
func recorded(path string, want artifact) bool {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || !ownedByCurrentUser(fi) || fi.Size() != want.Size {
		return false
	}
	p := recordPath(path)
	fi, err = os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() || !ownedByCurrentUser(fi) || fi.Mode()&0o022 != 0 || fi.Size() > 4<<10 {
		return false
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	var r record
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil {
		return false
	}
	id, err := identify(path)
	return err == nil && r == record{Format: recordFormat, SHA256: want.SHA256, fileID: id}
}

// verifyAndRecord is verifyFile that leaves a record of its success. The record is only a
// shortcut for the next start: without one that start hashes.
func verifyAndRecord(ctx context.Context, path string, want artifact, wrap func(io.Reader) io.Reader) (bool, error) {
	started := time.Now()
	before, idErr := identify(path)
	ok, err := verifyReader(ctx, path, want, wrap)
	if !ok || err != nil {
		if ctx.Err() == nil {
			_ = os.Remove(recordPath(path))
		}
		return ok, err
	}
	after, afterErr := identify(path)
	if idErr != nil || afterErr != nil || before != after || !time.Unix(0, before.Ctime).Before(started.Add(-recordSettle)) {
		return true, nil
	}
	if data, err := json.Marshal(record{Format: recordFormat, SHA256: want.SHA256, fileID: before}); err == nil {
		_ = atomicWrite(ctx, recordPath(path), bytes.NewReader(data), digestOf(data), 0o600)
	}
	return true, nil
}

// recordUnpacked writes .verified records for images that were just decompressed and verified in
// place, after waiting recordSettle so any subsequent modification produces a strictly newer ctime.
func recordUnpacked(ctx context.Context, images []checkedImage) {
	before := make([]fileID, len(images))
	valid := make([]bool, len(images))
	for i, img := range images {
		if id, err := identify(img.path); err == nil {
			before[i], valid[i] = id, true
		}
	}
	if !sleep(ctx, recordSettle+100*time.Millisecond) {
		return
	}
	now := time.Now()
	for i, img := range images {
		if !valid[i] {
			continue
		}
		after, err := identify(img.path)
		if err != nil || before[i] != after || !time.Unix(0, before[i].Ctime).Before(now.Add(-recordSettle)) {
			continue
		}
		if data, err := json.Marshal(record{Format: recordFormat, SHA256: img.want.SHA256, fileID: before[i]}); err == nil {
			_ = atomicWrite(ctx, recordPath(img.path), bytes.NewReader(data), digestOf(data), 0o600)
		}
	}
}

// sweepRecords removes the records of images that are gone (pruned with their release).
func sweepRecords(dir string) {
	records, _ := filepath.Glob(filepath.Join(dir, ".*.verified"))
	for _, r := range records {
		image := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(r), "."), ".verified")
		if _, err := os.Lstat(filepath.Join(dir, image)); errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(r)
		}
	}
}

// ImageCheck hashes the images again that Prepare took as verified from their record or has just
// fetched, and knows which of them turned out to be corrupt. A nil ImageCheck has nothing to check.
type ImageCheck struct {
	images []checkedImage
	log    *slog.Logger
	delay  time.Duration

	mu  sync.Mutex
	bad map[string]error
}

type checkedImage struct {
	path string
	want artifact
}

func (c *ImageCheck) add(path string, want artifact) {
	c.images = append(c.images, checkedImage{path, want})
}

// Err says why no machine may start from the image at path; nil if nothing is known against it.
func (c *ImageCheck) Err(path string) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bad[path]
}

// Run checks the images one after the other, at the lowest priority and working at most a quarter of
// the time. Call it once, when the server is up.
func (c *ImageCheck) Run(ctx context.Context) {
	if c == nil || len(c.images) == 0 || !sleep(ctx, c.delay) {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Never unlocked: the thread ends with this goroutine and takes its priority along.
		runtime.LockOSThread()
		lowerThreadPriority()
		for _, img := range c.images {
			c.check(ctx, img)
		}
	}()
	<-done
}

func (c *ImageCheck) check(ctx context.Context, img checkedImage) {
	started := time.Now()
	rest := func(r io.Reader) io.Reader { return &restingReader{ctx: ctx, r: r, since: time.Now()} }
	ok, err := verifyAndRecord(ctx, img.path, img.want, rest)
	if corrupt(err) && ctx.Err() == nil {
		// Once more, before machines are refused over one bad read.
		ok, err = verifyAndRecord(ctx, img.path, img.want, rest)
	}
	if err == nil && !ok {
		err = os.ErrNotExist
	}
	switch {
	case ctx.Err() != nil:
	case corrupt(err):
		c.mu.Lock()
		c.bad[img.path] = fmt.Errorf("%s is corrupt (%w): remove it and restart agenthold, which restores it", img.path, err)
		c.mu.Unlock()
		c.log.Error("an image machines boot from is corrupt: running machines are left alone, no machine starts from it; remove it and restart agenthold, which restores it", "path", img.path, "err", err)
	case err != nil:
		c.log.Error("could not verify an image machines boot from; the next start does", "path", img.path, "err", err)
	default:
		c.log.Info("verified image again", "path", img.path, "took", time.Since(started).Round(time.Millisecond).String())
	}
}

// corrupt tells wrong or unreadable content from passing trouble such as too many open files.
func corrupt(err error) bool { return errors.Is(err, errChecksum) || errors.Is(err, syscall.EIO) }

// restingReader rests after every few milliseconds of reading and hashing.
type restingReader struct {
	ctx   context.Context
	r     io.Reader
	since time.Time
}

func (r *restingReader) Read(p []byte) (int, error) {
	if worked := time.Since(r.since); worked > 10*time.Millisecond {
		if !sleep(r.ctx, min(worked*checkRest, 5*time.Second)) {
			return 0, r.ctx.Err()
		}
		r.since = time.Now()
	}
	return r.r.Read(p)
}
