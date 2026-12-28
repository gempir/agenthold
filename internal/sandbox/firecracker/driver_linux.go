//go:build linux

package firecracker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/sandboxd"
)

// Driver serializes operations using a context-cancellable filesystem lock.
// The lock also protects address allocation across reopened Driver instances.
// VMMs survive controller restarts; persisted PID start times prevent signaling
// unrelated processes after PID reuse. No boot token is stored in a manifest.
type Driver struct {
	snapshotMu      sync.Mutex
	snapshotPending int64 // bytes reserved for in-flight snapshots
	assetsMu        sync.RWMutex
	cfg             Config
	// initrd is the initramfs carrying cfg.SandboxdPath (see initrd_linux.go).
	initrd string
	// host is what snapshots are checked against (see snapshot_linux.go).
	host hostIdentity
	// maxGuestMB caps a guest's RAM to what this host can back (0: no cap).
	maxGuestMB int64
	// disk is an internal provisioning seam for unprivileged unit tests.
	disk func(string, int64, uint32, uint32) error
	// chown hands cloned disks to the clone's VMM user (nil: os.Chown).
	chown func(path string, uid, gid int) error

	// cloning counts running Clone calls per source. Their disks are read
	// without the driver lock held, so nothing else may start or remove them.
	cloningMu sync.Mutex
	cloning   map[sandbox.ID]int
	// suspending are the machines a sleep is snapshotting without the driver
	// lock (see lockIdle); the channel closes when it is done.
	suspending map[sandbox.ID]chan struct{}
	// destinations are the ids a Clone is currently writing (see claimDestination).
	destinations map[sandbox.ID]chan struct{}

	// hugeWatching tracks live watchHugePages goroutines per sandbox so
	// Start and Attach never run duplicate watchers for the same VMM process.
	hugeMu       sync.Mutex
	hugeWatching map[sandbox.ID]process

	// balloonWatching tracks live watchBalloon goroutines per sandbox.
	balloonMu       sync.Mutex
	balloonWatching map[sandbox.ID]process

	exitWatching sync.Map // process -> struct{}, the VMMs watchExit watches

	// reading are the turns of the machines whose files are read ahead of
	// their wake, reads their last start until it is noted (see readAhead).
	reading       turns
	reads         sync.Map // sandbox.ID -> *wakeReads
	noteLocks     sync.Map // sandbox.ID -> *sync.Mutex, held to replace a note
	nonRotational bool     // DataDir sits on SSD/NVMe: skip HDD readahead
}

var (
	_ sandbox.Driver       = (*Driver)(nil)
	_ sandbox.Attacher     = (*Driver)(nil)
	_ sandbox.HarnessNoter = (*Driver)(nil)
)

type process struct {
	PID       int    `json:"pid"`
	StartTime string `json:"startTime"`
}
type manifest struct {
	BaseImagePath string        `json:"baseImagePath"`
	Layers        []LayerFile   `json:"layers,omitempty"`
	Version       int           `json:"version"`
	Spec          sandbox.Spec  `json:"spec"`
	Subnet        netip.Prefix  `json:"subnet"`
	UID           uint32        `json:"uid"`
	GID           uint32        `json:"gid"`
	State         sandbox.State `json:"state"`
	Process       process       `json:"process,omitempty"`
	// Fresh marks a clone that has not booted yet: its first boot is told to
	// reset the machine identity it inherited with the copied disks.
	Fresh bool `json:"fresh,omitempty"`
	// Resumable: the running VM has the vsock device a resume from a
	// snapshot needs. Balloon: it has a balloon device.
	Resumable bool `json:"resumable,omitempty"`
	Balloon   bool `json:"balloon,omitempty"`
	// MemoryMB is the RAM the VM was last booted with (see bootMemory).
	MemoryMB int64 `json:"memoryMb,omitempty"`
}

// New validates runtime artifacts and opens the persistent driver. It does not
// stop existing microVMs. Call Attach for running VMs during reconciliation to
// restore node-side network attribution/policy.
func New(ctx context.Context, cfg Config) (*Driver, error) {
	var err error
	cfg, err = cfg.normalized()
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.RegisterNetwork == nil {
		return nil, errors.New("guest firewall register/unregister callbacks are required")
	}
	if err := CheckHost(ctx); err != nil {
		return nil, err
	}
	if err := checkRuntimeFiles(cfg); err != nil {
		return nil, err
	}
	for _, dir := range []string{cfg.DataDir, filepath.Join(cfg.DataDir, "agents"), cfg.JailDir} {
		if err = os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	d := &Driver{cfg: cfg}
	unlock, err := d.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if d.initrd, err = writeInitrd(cfg.DataDir, cfg.SandboxdPath); err != nil {
		return nil, fmt.Errorf("sandboxd initramfs: %w", err)
	}
	if d.host, err = readHostIdentity(cfg); err != nil {
		return nil, fmt.Errorf("host identity for snapshots: %w", err)
	}
	if total, merr := hostMemoryMB(); merr != nil {
		cfg.Log.Warn("guest memory is not limited to the host's", "err", merr)
	} else {
		d.maxGuestMB = maxGuestMemoryMB(total, cfg.MemoryOverheadMB)
	}
	d.nonRotational = isNonRotationalDir(cfg.DataDir)
	// Fail closed on corrupt/foreign manifests: never reuse a potentially live
	// VM's addresses or uid. New performs no destructive reconciliation.
	if _, err = d.manifests(); err != nil {
		return nil, err
	}
	return d, nil
}

// checkRuntimeFiles checks the runtime artifacts New is given: regular files,
// the VMM binaries executable, what jailed VMM users read readable, and the
// sandboxd every guest boots as PID 1 not writable by group or others.
func checkRuntimeFiles(cfg Config) error {
	for name, p := range map[string]string{"base image": cfg.BaseImagePath, "kernel": cfg.KernelPath, "firecracker": cfg.FirecrackerPath, "jailer": cfg.JailerPath, "sandboxd": cfg.SandboxdPath} {
		st, e := os.Stat(p)
		if e != nil {
			return fmt.Errorf("%s: %w", name, e)
		}
		if !st.Mode().IsRegular() {
			return fmt.Errorf("%s must be a regular file", name)
		}
		if (name == "jailer" || name == "firecracker") && st.Mode()&0o111 == 0 {
			return fmt.Errorf("%s is not executable", name)
		}
		if (name == "base image" || name == "kernel") && st.Mode()&0o004 == 0 {
			return fmt.Errorf("%s must be readable by jailed VMM users", name)
		}
		// Every guest boots it as PID 1: nobody but its owner may change it.
		if name == "sandboxd" && st.Mode()&0o022 != 0 {
			return fmt.Errorf("%s must not be writable by group or others", name)
		}
	}
	for i, l := range cfg.DefaultLayers {
		if err := checkLayerFile(fmt.Sprintf("default layer %d", i), l); err != nil {
			return err
		}
	}
	return nil
}

func checkLayerFile(name string, l LayerFile) error {
	if err := validateLayerFile(l); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	st, err := os.Stat(l.Path)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%s must be a regular file", name)
	}
	if st.Mode()&0o004 == 0 {
		return fmt.Errorf("%s must be readable by jailed VMM users", name)
	}
	return nil
}

// BaseImagePath returns the current default base image path for new or rebuilt machines.
func (d *Driver) BaseImagePath() string {
	d.assetsMu.RLock()
	defer d.assetsMu.RUnlock()
	return d.cfg.BaseImagePath
}

func (d *Driver) baseImagePath() string { return d.BaseImagePath() }

func (d *Driver) kernelPath() string {
	d.assetsMu.RLock()
	defer d.assetsMu.RUnlock()
	return d.cfg.KernelPath
}

func (d *Driver) defaultLayers() []LayerFile {
	d.assetsMu.RLock()
	defer d.assetsMu.RUnlock()
	return slices.Clone(d.cfg.DefaultLayers)
}

func (d *Driver) hostIdentity() hostIdentity {
	d.assetsMu.RLock()
	defer d.assetsMu.RUnlock()
	return d.host
}

// UpdateAssets validates and atomically swaps active guest runtime assets on a running Driver.
func (d *Driver) UpdateAssets(u AssetUpdate) error {
	var newKernel, newKernelSHA, newBase string
	var newLayers []LayerFile
	if u.KernelPath != "" {
		abs, err := filepath.Abs(u.KernelPath)
		if err != nil {
			return fmt.Errorf("kernel: %w", err)
		}
		st, err := os.Stat(abs)
		if err != nil {
			return fmt.Errorf("kernel: %w", err)
		}
		if !st.Mode().IsRegular() || st.Mode()&0o004 == 0 {
			return errors.New("kernel must be a world-readable regular file")
		}
		sha, err := fileSHA256(abs)
		if err != nil {
			return fmt.Errorf("kernel sha256: %w", err)
		}
		newKernel, newKernelSHA = abs, sha
	}
	if u.BaseImagePath != "" {
		abs, err := filepath.Abs(u.BaseImagePath)
		if err != nil {
			return fmt.Errorf("base image: %w", err)
		}
		st, err := os.Stat(abs)
		if err != nil {
			return fmt.Errorf("base image: %w", err)
		}
		if !st.Mode().IsRegular() || st.Mode()&0o004 == 0 {
			return errors.New("base image must be a world-readable regular file")
		}
		newBase = abs
	}
	if u.HasDefaultLayers {
		if len(u.DefaultLayers) > sandboxd.MaxGuestLayers {
			return fmt.Errorf("too many default layers (%d, max %d)", len(u.DefaultLayers), sandboxd.MaxGuestLayers)
		}
		newLayers = make([]LayerFile, len(u.DefaultLayers))
		for i, l := range u.DefaultLayers {
			if err := checkLayerFile(fmt.Sprintf("default layer %d", i), l); err != nil {
				return err
			}
			newLayers[i] = l
		}
	}
	d.assetsMu.Lock()
	defer d.assetsMu.Unlock()
	if newKernel != "" {
		d.cfg.KernelPath = newKernel
		d.host.kernel = newKernelSHA
	}
	if newBase != "" {
		d.cfg.BaseImagePath = newBase
	}
	if u.HasDefaultLayers {
		d.cfg.DefaultLayers = newLayers
	}
	return nil
}

// activeLayers returns all read-only layers attached to m in overlayfs
// precedence order: m's pinned custom layers first, then dynamic node layers,
// then static node default layers.
func (d *Driver) activeLayers(m *manifest) []LayerFile {
	var extra []LayerFile
	if d.cfg.ExtraDefaultLayers != nil {
		for _, l := range d.cfg.ExtraDefaultLayers() {
			if checkLayerFile("extra default layer", l) == nil {
				extra = append(extra, l)
			}
		}
	}
	def := d.defaultLayers()
	if len(m.Layers) == 0 && len(extra) == 0 && len(def) == 0 {
		return nil
	}
	out := make([]LayerFile, 0, len(m.Layers)+len(extra)+len(def))
	out = append(out, m.Layers...)
	for _, l := range extra {
		if len(out)+len(def) < sandboxd.MaxGuestLayers {
			out = append(out, l)
		}
	}
	out = append(out, def...)
	return out
}

func (d *Driver) resolveLayers(ctx context.Context, refs []string) ([]LayerFile, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	defCount := len(d.defaultLayers())
	if len(refs)+defCount > sandboxd.MaxGuestLayers {
		return nil, fmt.Errorf("too many total layers (%d custom + %d default, max %d)", len(refs), defCount, sandboxd.MaxGuestLayers)
	}
	if d.cfg.ResolveLayer == nil {
		return nil, errors.New("custom layers requested but layer resolution is not configured")
	}
	out := make([]LayerFile, 0, len(refs))
	for i, ref := range refs {
		l, err := d.cfg.ResolveLayer(ctx, ref)
		if err != nil {
			return nil, fmt.Errorf("resolve layer %q: %w", ref, err)
		}
		if err := checkLayerFile(fmt.Sprintf("layer %d (%s)", i, ref), l); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

// Name implements sandbox.Driver.
func (d *Driver) Name() string { return "firecracker" }

func (d *Driver) dir(id sandbox.ID) string { return filepath.Join(d.cfg.DataDir, "agents", string(id)) }

func (d *Driver) jailID(id sandbox.ID) string {
	s := sha256.Sum256([]byte(id))
	return "ah" + hex.EncodeToString(s[:12])
}

func (d *Driver) jailRoot(id sandbox.ID) string {
	return filepath.Join(d.cfg.JailDir, filepath.Base(d.cfg.FirecrackerPath), d.jailID(id), "root")
}
func (d *Driver) socket(id sandbox.ID) string { return filepath.Join(d.jailRoot(id), "api.sock") }

// TapName is stable across boots and controller restarts, and always matches
// the host firewall's ah* interface prefix (Linux IFNAMSIZ is 16).
func TapName(id sandbox.ID) string {
	s := sha256.Sum256([]byte(id))
	return "ah" + hex.EncodeToString(s[:6])
}

func (d *Driver) lock(ctx context.Context) (func(), error) {
	f, err := os.OpenFile(filepath.Join(d.cfg.DataDir, "driver.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		if err = ctx.Err(); err != nil {
			_ = f.Close()
			return nil, err
		}
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EAGAIN) {
			_ = f.Close()
			return nil, err
		}
		if err = delay(ctx, 20*time.Millisecond); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
}

func delay(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (d *Driver) load(id sandbox.ID) (*manifest, error) {
	if !validID(string(id)) {
		return nil, sandbox.ErrNotFound
	}
	data, err := os.ReadFile(filepath.Join(d.dir(id), "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, sandbox.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var m manifest
	if err = json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("sandbox %s manifest: %w", id, err)
	}
	if !filepath.IsAbs(m.BaseImagePath) || m.Version != 1 || m.Spec.AgentID != string(id) || !m.Subnet.IsValid() || m.Subnet.Bits() != 30 || !d.cfg.NetworkPool.Contains(m.Subnet.Addr()) || m.Subnet != m.Subnet.Masked() || m.UID == 0 || m.GID == 0 {
		return nil, fmt.Errorf("sandbox %s has an invalid manifest or is outside the configured network pool", id)
	}
	if len(m.Layers) > sandboxd.MaxGuestLayers {
		return nil, fmt.Errorf("sandbox %s has too many layers", id)
	}
	for i, l := range m.Layers {
		if err := validateLayerFile(l); err != nil {
			return nil, fmt.Errorf("sandbox %s manifest layer %d: %w", id, i, err)
		}
	}
	if err := d.recoverProcess(id, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func (d *Driver) save(id sandbox.ID, m *manifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(d.dir(id), "state.json"), data, 0o600)
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (d *Driver) manifests() (map[sandbox.ID]*manifest, error) {
	entries, err := os.ReadDir(filepath.Join(d.cfg.DataDir, "agents"))
	if err != nil {
		return nil, err
	}
	out := map[sandbox.ID]*manifest{}
	used := map[netip.Prefix]sandbox.ID{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		id := sandbox.ID(e.Name())
		m, err := d.load(id)
		if errors.Is(err, sandbox.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if other, ok := used[m.Subnet]; ok {
			return nil, fmt.Errorf("sandboxes %s and %s share a subnet", id, other)
		}
		used[m.Subnet] = id
		out[id] = m
	}
	return out, nil
}

// Create implements sandbox.Driver.
func (d *Driver) Create(ctx context.Context, s sandbox.Spec) (result sandbox.ID, resultErr error) {
	if err := validateSpec(s); err != nil {
		return "", err
	}
	layers, err := d.resolveLayers(ctx, s.Layers)
	if err != nil {
		return "", err
	}
	id := sandbox.ID(s.AgentID)
	unlock, err := d.lock(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	if _, err = d.load(id); err == nil {
		return id, nil
	} else if !errors.Is(err, sandbox.ErrNotFound) {
		return "", err
	}
	all, err := d.manifests()
	if err != nil {
		return "", err
	}
	used := make([]netip.Prefix, 0, len(all))
	for _, m := range all {
		used = append(used, m.Subnet)
	}
	subnet, index, err := allocate(d.cfg.NetworkPool, used)
	if err != nil {
		return "", err
	}
	if len(d.socket(id)) > 107 {
		return "", errors.New("jailer API socket path exceeds 107 bytes; configure a shorter JailDir")
	}
	if err = os.MkdirAll(d.dir(id), 0o700); err != nil {
		return "", err
	}
	// Only remove files this attempt created. Destroy(KeepHome) may have left
	// valuable home data behind. A manifest saved before an fsync error owns its
	// disks and remains recoverable instead of being torn apart by rollback.
	var fresh []string
	for _, name := range []string{"home.ext4", "overlay.ext4"} {
		p := filepath.Join(d.dir(id), name)
		_, e := os.Lstat(p)
		if errors.Is(e, os.ErrNotExist) {
			fresh = append(fresh, p)
		} else if e != nil {
			return "", e
		}
	}
	defer func() {
		if resultErr == nil {
			return
		}
		if _, e := os.Stat(filepath.Join(d.dir(id), "state.json")); e == nil {
			return
		}
		for _, p := range fresh {
			_ = os.Remove(p)
		}
		_ = os.Remove(d.dir(id))
	}()
	m := &manifest{BaseImagePath: d.baseImagePath(), Layers: layers, Version: 1, Spec: s, Subnet: subnet, UID: d.cfg.UIDBase + index, GID: d.cfg.GIDBase + index, State: sandbox.StateCreated}
	m.Spec.Env = maps.Clone(s.Env)
	m.Spec.Layers = slices.Clone(s.Layers)
	overlay, home := capacities(d.cfg, s)
	// Kept home disks can be reused after Destroy(KeepHome), but never resized
	// implicitly. A failed Create cannot truncate existing user data.
	if err = d.provisionDisk(filepath.Join(d.dir(id), "home.ext4"), home, m.UID, m.GID); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = d.provisionDisk(filepath.Join(d.dir(id), "overlay.ext4"), overlay, m.UID, m.GID); err != nil {
		return "", err
	}
	if err = d.save(id, m); err != nil {
		return "", err
	}
	return id, nil
}

// Status implements sandbox.Driver.
func (d *Driver) Status(ctx context.Context, id sandbox.ID) (sandbox.Status, error) {
	unlock, err := d.lock(ctx)
	if err != nil {
		return sandbox.Status{}, err
	}
	defer unlock()
	m, err := d.load(id)
	if errors.Is(err, sandbox.ErrNotFound) {
		return sandbox.Status{State: sandbox.StateMissing}, nil
	}
	if err != nil {
		return sandbox.Status{}, err
	}
	if d.suspendingNow(id) != nil {
		// Running until its sleep is done; its VM is paused on purpose.
		return sandbox.Status{State: sandbox.StateRunning, Subnet: m.Subnet, GatewayIP: m.Subnet.Addr().Next().String()}, nil
	}
	running, err := d.running(m)
	if err != nil {
		return sandbox.Status{}, err
	}
	if running {
		state, e := d.guestState(ctx, id)
		if e != nil {
			return sandbox.Status{}, e
		}
		if state == "Paused" {
			if err := d.unpause(ctx, id, m, sandbox.Boot{}); err != nil {
				return sandbox.Status{}, err
			}
		}
		if state != "Running" && state != "Paused" {
			if e = d.kill(m); e != nil {
				return sandbox.Status{}, e
			}
			if e = d.waitExit(ctx, m); e != nil {
				return sandbox.Status{}, e
			}
			running = false
		}
	}
	if m.Process.PID != 0 && !running {
		if err = d.finish(ctx, id, m); err != nil {
			return sandbox.Status{}, err
		}
	}
	state := m.State
	if running {
		state = sandbox.StateRunning
	}
	return sandbox.Status{State: state, Subnet: m.Subnet, GatewayIP: m.Subnet.Addr().Next().String()}, nil
}

// Attach implements sandbox.Attacher.
func (d *Driver) Attach(ctx context.Context, id sandbox.ID) error {
	unlock, err := d.lockIdle(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := d.load(id)
	if err != nil {
		return err
	}
	running, err := d.running(m)
	if err != nil {
		return err
	}
	if !running {
		return nil
	}
	d.watchExit(id, m.Process)
	if err = d.ensureTap(ctx, id, m); err != nil {
		return err
	}
	if d.cfg.RegisterNetwork != nil {
		if err = d.cfg.RegisterNetwork(ctx, TapName(id), m.Subnet.Addr().Next().Next()); err != nil {
			return err
		}
	}
	d.watchHugePages(id, m.Process, vmMemory(m), true)
	if m.Balloon {
		d.watchBalloon(id, m.Process, vmMemory(m))
	}
	return nil
}

// Start implements sandbox.Driver. A machine with a valid snapshot is
// resumed from it; if its guest does not reconnect within
// ResumeConnectTimeout it is cold booted instead.
func (d *Driver) Start(ctx context.Context, id sandbox.ID, boot sandbox.Boot) error {
	reads := d.readAhead(ctx, id)
	resumed, err := d.start(ctx, id, boot, true)
	if err == nil && resumed == nil {
		d.noteLater(reads)
	} else {
		d.stopReadAhead(id)
	}
	if err != nil || resumed == nil {
		return err
	}
	// The driver lock is not held while the guest reconnects.
	wctx, cancel := context.WithTimeout(ctx, d.cfg.ResumeConnectTimeout)
	err = d.cfg.WaitConnected(wctx, id)
	cancel()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	d.cfg.Log.Warn("resumed guest did not reconnect; cold booting", "sandbox", id, "err", err)
	unlock, err := d.lockIdle(ctx, id)
	if err != nil {
		return err
	}
	m, err := d.load(id)
	if err != nil {
		unlock()
		return err
	}
	if m.Process != *resumed {
		unlock()
		return nil // stopped or restarted meanwhile: not ours to replace
	}
	if err = d.kill(m); err == nil {
		err = d.waitExit(ctx, m)
	}
	unlock()
	if err != nil {
		return err
	}
	_, err = d.start(ctx, id, boot, false)
	return err
}

// connectedNow reports whether the machine's sandboxd holds a tunnel to the
// node right now (false when the node cannot tell).
func (d *Driver) connectedNow(ctx context.Context, id sandbox.ID) bool {
	if d.cfg.WaitConnected == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	return d.cfg.WaitConnected(ctx, id) == nil
}

// checkImages refuses to start m from an image known to be corrupt.
func (d *Driver) checkImages(m *manifest) error {
	if d.cfg.CheckImage == nil {
		return nil
	}
	if err := d.cfg.CheckImage(m.BaseImagePath); err != nil {
		return err
	}
	for _, l := range d.activeLayers(m) {
		if err := d.cfg.CheckImage(l.Path); err != nil {
			return err
		}
	}
	return nil
}

// start boots or resumes the VM with the driver lock held. It returns the
// resumed VMM's process when it resumed one.
func (d *Driver) start(ctx context.Context, id sandbox.ID, boot sandbox.Boot, allowResume bool) (resumed *process, err error) {
	unlock, err := d.lockIdle(ctx, id)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err = d.notCloning(id); err != nil {
		return nil, err
	}
	m, err := d.load(id)
	if err != nil {
		return nil, err
	}
	running, err := d.running(m)
	if err != nil {
		return nil, err
	}
	if running {
		state, e := d.guestState(ctx, id)
		if e != nil {
			return nil, e
		}
		if state == "Paused" {
			return nil, d.unpause(ctx, id, m, boot)
		}
		if state == "Running" {
			// The VM outlived an earlier start (the controller stopped waiting
			// for its tunnel, or the node restarted): its sandboxd holds a
			// token the node no longer accepts. Hand it this start's token;
			// a guest that cannot take it (still booting, or no vsock) is
			// booted again so that it reads the token from its config disk.
			if boot.Token == "" || d.connectedNow(ctx, id) {
				return nil, nil
			}
			if m.Resumable {
				_, e = d.sendResume(ctx, id, boot)
				if e == nil {
					d.cfg.Log.Info("machine was running; handed it the new tunnel token", "sandbox", id)
					return nil, nil
				}
			} else {
				e = errors.New("the machine has no vsock device")
			}
			d.cfg.Log.Warn("machine is running but did not take the new tunnel token; booting it again", "sandbox", id, "err", e)
		}
		if e = d.kill(m); e != nil {
			return nil, e
		}
		if e = d.waitExit(ctx, m); e != nil {
			return nil, e
		}
	}
	if boot.AgentID != m.Spec.AgentID {
		return nil, errors.New("boot agent id does not match sandbox")
	}
	if err = d.finish(ctx, id, m); err != nil {
		return nil, err
	}
	if err = d.checkImages(m); err != nil {
		return nil, err
	}
	if allowResume && d.cfg.Snapshots {
		ok, e := d.resume(ctx, id, m, boot)
		if ok {
			p := m.Process
			return &p, nil
		}
		if e != nil {
			if alive, re := d.running(m); re != nil || alive {
				return nil, errors.Join(e, re, errors.New("resume failed and its VMM could not be stopped"))
			}
			d.cfg.Log.Warn("cannot resume from snapshot; cold booting", "sandbox", id, "err", e)
		}
	}
	// A cold boot writes to the disks: no snapshot may survive it.
	if err = d.discardSnapshot(id); err != nil {
		return nil, err
	}
	// From here every failure unwinds mounts, network, cgroup and the config disk.
	defer func() {
		if err != nil {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			killErr := d.kill(m)
			if killErr == nil {
				killErr = d.waitExit(cleanupCtx, m)
			}
			if killErr == nil {
				killErr = d.finish(cleanupCtx, id, m)
			}
			err = errors.Join(err, killErr)
		}
	}()
	if err = d.prepare(ctx, id, m, boot); err != nil {
		return nil, err
	}
	if err = d.ensureTap(ctx, id, m); err != nil {
		return nil, err
	}
	if d.cfg.RegisterNetwork != nil {
		if err = d.cfg.RegisterNetwork(ctx, TapName(id), m.Subnet.Addr().Next().Next()); err != nil {
			return nil, err
		}
	}
	return nil, d.launch(ctx, id, m)
}

// Stop implements sandbox.Driver.
func (d *Driver) Stop(ctx context.Context, id sandbox.ID) error {
	d.stopReadAhead(id)
	unlock, err := d.lockIdle(ctx, id)
	if err != nil {
		return err
	}
	m, err := d.load(id)
	if err != nil {
		unlock()
		return err
	}
	if running, e := d.running(m); e == nil && running && d.canSnapshot(m) && d.notCloning(id) == nil {
		// The snapshot takes seconds: other machines' operations go on, this
		// one's wait (lockIdle), and Status reports it running meanwhile.
		d.beginSuspend(id)
		unlock()
		err = d.suspend(ctx, id, m)
		relock, lerr := d.lock(context.WithoutCancel(ctx))
		d.endSuspend(id)
		if lerr != nil {
			return errors.Join(err, lerr)
		}
		unlock = relock
		if err == nil {
			// finish only now, under the lock: network, jail, cgroup.
			err = d.finish(context.WithoutCancel(ctx), id, m)
			unlock()
			return err
		}
		d.cfg.Log.Warn("sleep without a memory snapshot", "sandbox", id, "err", err)
		if ctx.Err() != nil {
			unlock()
			return ctx.Err()
		}
		if m, err = d.load(id); err != nil {
			unlock()
			return err
		}
	}
	defer unlock()
	return d.stop(ctx, id, m)
}

func (d *Driver) stop(ctx context.Context, id sandbox.ID, m *manifest) error {
	running, err := d.running(m)
	if err != nil {
		return err
	}
	if !running {
		return d.finish(ctx, id, m)
	}
	grace, cancel := context.WithTimeout(ctx, d.cfg.StopTimeout)
	defer cancel()
	endAsking := d.askShutdown(grace, id, m)
	waitErr := d.waitExit(grace, m)
	endAsking()
	// A caller cancellation still must not leave an untracked, running VM.
	cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cleanupCancel()
	if waitErr != nil {
		if err = d.kill(m); err != nil {
			return errors.Join(waitErr, err)
		}
		if err = d.waitExit(cleanupCtx, m); err != nil {
			return errors.Join(waitErr, err)
		}
	}
	err = d.finish(cleanupCtx, id, m)
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), err)
	}
	// Exceeding the shutdown grace is a successful forced stop. Disks are kept;
	// ext4's journal is recovered by sandboxd on the next cold boot.
	return err
}

// Destroy implements sandbox.Driver.
func (d *Driver) Destroy(ctx context.Context, id sandbox.ID, opts sandbox.DestroyOpts) error {
	d.stopReadAhead(id)
	unlock, err := d.lockIdle(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	if err = d.notCloning(id); err != nil {
		return err
	}
	m, err := d.load(id)
	if errors.Is(err, sandbox.ErrNotFound) {
		// Without a manifest no sandbox exists, but an interrupted clone can
		// leave its half-copied disks. KeepHome files are the user's: keep.
		if !opts.KeepHome && validID(string(id)) {
			return os.RemoveAll(d.dir(id))
		}
		return nil
	}
	if err != nil {
		return err
	}
	if err = d.stop(ctx, id, m); err != nil {
		return err
	}
	if !opts.KeepHome {
		return os.RemoveAll(d.dir(id))
	}
	if err = d.discardSnapshot(id); err != nil {
		return err
	}
	for _, name := range []string{"overlay.ext4", "serial.log", wakeNoteName, "state.json"} {
		if err = os.Remove(filepath.Join(d.dir(id), name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Rebuild resets only the system disk. The persistent home file is never
// replaced, copied, formatted or shrunk by this operation.
func (d *Driver) Rebuild(ctx context.Context, id sandbox.ID, s sandbox.Spec) error {
	if err := validateSpec(s); err != nil {
		return err
	}
	if string(id) != s.AgentID {
		return errors.New("reset system: sandbox id does not match agent")
	}
	layers, err := d.resolveLayers(ctx, s.Layers)
	if err != nil {
		return err
	}
	unlock, err := d.lockIdle(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	if err = d.notCloning(id); err != nil {
		return err
	}
	m, err := d.load(id)
	if err != nil {
		return err
	}
	if err = d.stop(ctx, id, m); err != nil {
		return err
	}
	// The system disk is replaced: a snapshot of the old one is meaningless.
	if err = d.discardSnapshot(id); err != nil {
		return err
	}
	overlay, home := capacities(d.cfg, s)
	st, err := os.Stat(filepath.Join(d.dir(id), "home.ext4"))
	if err != nil {
		return err
	}
	if s.Resources.DiskGB > 0 && st.Size() > home {
		return errors.New("reset system cannot shrink the persistent home disk")
	}
	pending := filepath.Join(d.dir(id), "overlay.pending")
	_ = os.Remove(pending)
	if err = d.provisionDisk(pending, overlay, m.UID, m.GID); err != nil {
		return err
	}
	defer os.Remove(pending)
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = os.Rename(pending, filepath.Join(d.dir(id), "overlay.ext4")); err != nil {
		return err
	}
	m.BaseImagePath = d.baseImagePath()
	m.Layers = layers
	m.Spec = s
	m.Spec.Env = maps.Clone(s.Env)
	m.Spec.Layers = slices.Clone(s.Layers)
	m.State = sandbox.StateStopped
	return d.save(id, m)
}
