// Package fake is an in-process sandbox driver for tests and for UI work
// without Docker. Each sandbox's home is a real directory, so persistence
// across stop, start and rebuild can be tested.
package fake

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/sandboxd"
)

// Sandbox is the fake's record of one sandbox.
type Sandbox struct {
	Spec    sandbox.Spec
	State   sandbox.State
	HomeDir string
	Starts  int
	Boot    sandbox.Boot
	// ClonedFrom is the sandbox this one was cloned from, if any.
	ClonedFrom sandbox.ID
	// PreG1StaleBase makes Status report BaseStale, as an edge node running a
	// release before G1 does (see MarkPreG1StaleBase). TODO(G1+1): remove.
	PreG1StaleBase bool
}

// Driver implements sandbox.Driver in memory.
type Driver struct {
	dir string

	mu        sync.Mutex
	sandboxes map[sandbox.ID]*Sandbox
	// FailNext, if set, makes the next call of that operation fail ("create", "start", ...).
	failNext map[string]error
	// OnStart is called after a sandbox starts.
	OnStart func(id sandbox.ID, sb Sandbox, boot sandbox.Boot)
	// OnStop is called before a sandbox stops.
	OnStop func(id sandbox.ID)
	// OnClone is called while a clone copies, before it is registered. It may
	// block (to hold a clone in flight) and fail the clone.
	OnClone func(ctx context.Context, src sandbox.ID) error
	// OnExport is called before every read of a home export. It may block
	// (to hold a move in flight) and fail the export.
	OnExport func(ctx context.Context, src sandbox.ID) error
	// browser is the headless browser of the in-process sandboxd (see SetBrowser).
	browser sandboxd.BrowserDriver
}

// SetBrowser makes the in-process sandboxd of sandboxes started from now on
// drive this browser instead of Chromium.
func (d *Driver) SetBrowser(b sandboxd.BrowserDriver) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.browser = b
}

var _ sandbox.Driver = (*Driver)(nil)

// New returns a fake driver keeping home directories under dir.
func New(dir string) *Driver {
	return &Driver{dir: dir, sandboxes: map[sandbox.ID]*Sandbox{}, failNext: map[string]error{}}
}

// Name implements sandbox.Driver.
func (d *Driver) Name() string { return "fake" }

// FailNext makes the next call of op return err.
func (d *Driver) FailNext(op string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.failNext[op] = err
}

func (d *Driver) fail(op string) error {
	if err, ok := d.failNext[op]; ok {
		delete(d.failNext, op)
		return err
	}
	return nil
}

// Get returns a copy of a sandbox's record.
func (d *Driver) Get(id sandbox.ID) (Sandbox, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	sb, ok := d.sandboxes[id]
	if !ok {
		return Sandbox{}, false
	}
	return *sb, true
}

// Forget drops a sandbox as if it disappeared outside the platform.
func (d *Driver) Forget(id sandbox.ID) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.sandboxes, id)
}

// Create implements sandbox.Driver.
func (d *Driver) Create(_ context.Context, spec sandbox.Spec) (sandbox.ID, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.fail("create"); err != nil {
		return "", err
	}
	id := sandbox.ID("fake-" + spec.AgentID)
	if _, ok := d.sandboxes[id]; ok {
		return "", fmt.Errorf("sandbox %s already exists", id)
	}
	home := filepath.Join(d.dir, spec.AgentID, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		return "", err
	}
	d.sandboxes[id] = &Sandbox{Spec: spec, State: sandbox.StateCreated, HomeDir: home}
	return id, nil
}

// Start implements sandbox.Driver.
func (d *Driver) Start(_ context.Context, id sandbox.ID, boot sandbox.Boot) error {
	d.mu.Lock()
	if err := d.fail("start"); err != nil {
		d.mu.Unlock()
		return err
	}
	sb, ok := d.sandboxes[id]
	if !ok {
		d.mu.Unlock()
		return sandbox.ErrNotFound
	}
	if sb.State == sandbox.StateRunning {
		d.mu.Unlock()
		return nil
	}
	sb.State = sandbox.StateRunning
	sb.Starts++
	sb.Boot = boot
	hook, copySB := d.OnStart, *sb
	d.mu.Unlock()
	if hook != nil {
		hook(id, copySB, boot)
	}
	return nil
}

// Stop implements sandbox.Driver.
func (d *Driver) Stop(_ context.Context, id sandbox.ID) error {
	d.mu.Lock()
	if err := d.fail("stop"); err != nil {
		d.mu.Unlock()
		return err
	}
	sb, ok := d.sandboxes[id]
	if !ok {
		d.mu.Unlock()
		return sandbox.ErrNotFound
	}
	wasRunning := sb.State == sandbox.StateRunning
	sb.State = sandbox.StateStopped
	hook := d.OnStop
	d.mu.Unlock()
	if wasRunning && hook != nil {
		hook(id)
	}
	return nil
}

// Destroy implements sandbox.Driver.
func (d *Driver) Destroy(ctx context.Context, id sandbox.ID, opts sandbox.DestroyOpts) error {
	sb, ok := d.Get(id)
	if !ok {
		return nil
	}
	if sb.State == sandbox.StateRunning {
		if err := d.Stop(ctx, id); err != nil {
			return err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.fail("destroy"); err != nil {
		return err
	}
	delete(d.sandboxes, id)
	if !opts.KeepHome {
		return os.RemoveAll(filepath.Dir(sb.HomeDir))
	}
	return nil
}

// Status implements sandbox.Driver.
func (d *Driver) Status(_ context.Context, id sandbox.ID) (sandbox.Status, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	sb, ok := d.sandboxes[id]
	if !ok {
		return sandbox.Status{State: sandbox.StateMissing}, nil
	}
	return sandbox.Status{State: sb.State, GatewayIP: "127.0.0.1", BaseStale: sb.PreG1StaleBase}, nil
}

// MarkPreG1StaleBase makes the sandbox look like one on a pre-G1 edge node
// whose system disk is on an older base, until it is rebuilt.
// TODO(G1+1): remove with sandbox.Status.BaseStale.
func (d *Driver) MarkPreG1StaleBase(id sandbox.ID) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if sb, ok := d.sandboxes[id]; ok {
		sb.PreG1StaleBase = true
	}
}

// Rebuild implements sandbox.Driver.
func (d *Driver) Rebuild(ctx context.Context, id sandbox.ID, spec sandbox.Spec) error {
	if sb, ok := d.Get(id); ok && sb.State == sandbox.StateRunning {
		if err := d.Stop(ctx, id); err != nil {
			return err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.fail("rebuild"); err != nil {
		return err
	}
	home := filepath.Join(d.dir, spec.AgentID, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		return err
	}
	prev := d.sandboxes[id]
	starts := 0
	if prev != nil {
		starts = prev.Starts
	}
	d.sandboxes[id] = &Sandbox{Spec: spec, State: sandbox.StateStopped, HomeDir: home, Starts: starts}
	return nil
}

// Clone implements sandbox.Driver: the clone's home is a copy of the source's.
func (d *Driver) Clone(ctx context.Context, src sandbox.ID, spec sandbox.Spec) (sandbox.ID, error) {
	d.mu.Lock()
	hook := d.OnClone
	d.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, src); err != nil {
			return "", err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.fail("clone"); err != nil {
		return "", err
	}
	from, ok := d.sandboxes[src]
	if !ok {
		return "", sandbox.ErrNotFound
	}
	if from.State == sandbox.StateRunning {
		return "", fmt.Errorf("%w: %s", sandbox.ErrRunning, src)
	}
	id := sandbox.ID("fake-" + spec.AgentID)
	if _, ok := d.sandboxes[id]; ok {
		return id, nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	home := filepath.Join(d.dir, spec.AgentID, "home")
	if err := os.RemoveAll(home); err != nil {
		return "", err
	}
	if err := os.CopyFS(home, os.DirFS(from.HomeDir)); err != nil {
		_ = os.RemoveAll(filepath.Dir(home))
		return "", err
	}
	d.sandboxes[id] = &Sandbox{Spec: spec, State: sandbox.StateCreated, HomeDir: home, ClonedFrom: src}
	return id, nil
}

var (
	_ sandbox.HomeMover     = (*Driver)(nil)
	_ sandbox.DiskAccounter = (*Driver)(nil)
)

// ExportHome implements sandbox.HomeMover: the stream is a tar of the home
// directory. OnExport, if set, runs before each chunk is sent.
func (d *Driver) ExportHome(ctx context.Context, id sandbox.ID) (sandbox.HomeExport, io.ReadCloser, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.fail("export"); err != nil {
		return sandbox.HomeExport{}, nil, err
	}
	sb, ok := d.sandboxes[id]
	if !ok {
		return sandbox.HomeExport{}, nil, sandbox.ErrNotFound
	}
	if sb.State == sandbox.StateRunning {
		return sandbox.HomeExport{}, nil, fmt.Errorf("%w: %s", sandbox.ErrRunning, id)
	}
	size, err := dirSize(sb.HomeDir)
	if err != nil {
		return sandbox.HomeExport{}, nil, err
	}
	pr, pw := io.Pipe()
	go func() {
		tw := tar.NewWriter(pw)
		err := tw.AddFS(os.DirFS(sb.HomeDir))
		pw.CloseWithError(errors.Join(err, tw.Close()))
	}()
	hook := d.OnExport
	var r io.Reader = pr
	if hook != nil {
		r = &hookReader{r: pr, hook: func() error { return hook(ctx, id) }}
	}
	return sandbox.HomeExport{Size: size, DataBytes: size}, readCloser{r, pr}, nil
}

// ImportHome implements sandbox.HomeMover.
func (d *Driver) ImportHome(ctx context.Context, spec sandbox.Spec, _ sandbox.HomeExport, r io.Reader, progress func(int64)) (sandbox.ID, error) {
	d.mu.Lock()
	err := d.fail("import")
	d.mu.Unlock()
	if err != nil {
		return "", err
	}
	id := sandbox.ID("fake-" + spec.AgentID)
	if err := d.Destroy(ctx, id, sandbox.DestroyOpts{}); err != nil {
		return "", err
	}
	root := filepath.Join(d.dir, spec.AgentID)
	home := filepath.Join(root, "home")
	if err := os.RemoveAll(root); err != nil {
		return "", err
	}
	if err := untar(ctx, r, home, progress); err != nil {
		_ = os.RemoveAll(root)
		return "", err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sandboxes[id] = &Sandbox{Spec: spec, State: sandbox.StateCreated, HomeDir: home}
	return id, nil
}

// AllocatedDiskBytes implements sandbox.DiskAccounter.
func (d *Driver) AllocatedDiskBytes(ctx context.Context) (uint64, error) {
	per, err := d.SandboxDiskBytes(ctx)
	var total uint64
	for _, n := range per {
		total += n
	}
	return total, err
}

// SandboxDiskBytes implements sandbox.DiskAccounter: the size of each home's files.
func (d *Driver) SandboxDiskBytes(ctx context.Context) (map[sandbox.ID]uint64, error) {
	d.mu.Lock()
	homes := map[sandbox.ID]string{}
	for id, sb := range d.sandboxes {
		homes[id] = sb.HomeDir
	}
	d.mu.Unlock()
	out := map[sandbox.ID]uint64{}
	for id, home := range homes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := dirSize(home)
		if err != nil {
			continue
		}
		out[id] = uint64(n)
	}
	return out, nil
}

func dirSize(dir string) (int64, error) {
	var n int64
	err := filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.Type().IsRegular() {
			info, err := e.Info()
			if err != nil {
				return err
			}
			n += info.Size()
		}
		return nil
	})
	return n, err
}

func untar(ctx context.Context, r io.Reader, dir string, progress func(int64)) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(r)
	var done int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		path := filepath.Join(dir, filepath.FromSlash(h.Name))
		if !strings.HasPrefix(path, dir+string(filepath.Separator)) {
			return fmt.Errorf("tar entry %q escapes the home", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				return err
			}
			n, err := io.Copy(f, tr)
			err = errors.Join(err, f.Close())
			if err != nil {
				return err
			}
			done += n
			if progress != nil {
				progress(done)
			}
		}
	}
}

type readCloser struct {
	io.Reader
	c io.Closer
}

func (r readCloser) Close() error { return r.c.Close() }

type hookReader struct {
	r    io.Reader
	hook func() error
}

func (h *hookReader) Read(p []byte) (int, error) {
	if err := h.hook(); err != nil {
		return 0, err
	}
	return h.r.Read(p)
}
