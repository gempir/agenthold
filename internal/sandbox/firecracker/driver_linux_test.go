//go:build linux

package firecracker

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/sandboxd"
)

func unitDriver(t *testing.T) *Driver {
	t.Helper()
	cfg := testConfig(t.TempDir())
	// Nothing a unit test does may leave its temp dirs: not the jailer's
	// (short: unix socket paths), nor the cgroup hierarchy, which on a live host
	// belongs to the running service's microVMs.
	jails, err := os.MkdirTemp("", "ahj")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(jails) })
	cfg.JailDir = jails
	cfg.CgroupRoot = t.TempDir()
	cfg, err = cfg.normalized()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(cfg.DataDir, "agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	return &Driver{cfg: cfg, disk: func(path string, size int64, _, _ uint32) error {
		return ensureDisk(path, size, uint32(os.Getuid()), uint32(os.Getgid()))
	}}
}

func TestAllocation(t *testing.T) {
	pool := netip.MustParsePrefix("172.29.1.0/29")
	a, i, err := allocate(pool, nil)
	if err != nil || a.String() != "172.29.1.0/30" || i != 0 {
		t.Fatalf("%s %d %v", a, i, err)
	}
	b, i, err := allocate(pool, []netip.Prefix{a})
	if err != nil || b.String() != "172.29.1.4/30" || i != 1 {
		t.Fatalf("%s %d %v", b, i, err)
	}
	if _, _, err = allocate(pool, []netip.Prefix{a, b}); err == nil {
		t.Fatal("exhausted allocation succeeded")
	}
	if _, _, err = allocate(pool, []netip.Prefix{pool}); err == nil {
		t.Fatal("overlap succeeded")
	}
}

func TestConcurrentCreateAndRestart(t *testing.T) {
	d := unitDriver(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			id, err := d.Create(ctx, sandbox.Spec{AgentID: "ag_same"})
			if err != nil {
				t.Error(err)
			} else if id != "ag_same" {
				t.Error(id)
			}
		})
	}
	wg.Wait()
	id, err := d.Create(ctx, sandbox.Spec{AgentID: "ag_other"})
	if err != nil {
		t.Fatal(err)
	}
	// New driver object reads persisted manifests rather than an in-memory map.
	reopened := &Driver{cfg: d.cfg}
	a, err := reopened.Status(ctx, "ag_same")
	if err != nil {
		t.Fatal(err)
	}
	b, err := reopened.Status(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if a.State != sandbox.StateCreated || a.Subnet.Overlaps(b.Subnet) || a.GatewayIP == b.GatewayIP {
		t.Fatalf("bad persisted status %+v %+v", a, b)
	}
	m, err := d.load("ag_same")
	if err != nil {
		t.Fatal(err)
	}
	n, err := d.load(id)
	if err != nil {
		t.Fatal(err)
	}
	if m.UID == n.UID || m.GID == n.GID {
		t.Fatal("VM users are shared")
	}
	for _, name := range []string{"overlay.ext4", "home.ext4"} {
		st, err := os.Stat(filepath.Join(d.dir(id), name))
		if err != nil || st.Size() == 0 {
			t.Fatalf("disk %s %v", name, err)
		}
	}
	missing, err := d.Status(ctx, "../x")
	if err != nil || missing.State != sandbox.StateMissing {
		t.Fatalf("unsafe lookup: %+v %v", missing, err)
	}
	if err = d.Start(ctx, "unknown", sandbox.Boot{}); !errors.Is(err, sandbox.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestBootMemoryStaysWithinTheHost(t *testing.T) {
	d := unitDriver(t)
	d.maxGuestMB = maxGuestMemoryMB(7921, 128) // the demo host
	m := &manifest{Spec: sandbox.Spec{Resources: sandbox.Resources{CPUs: 1, MemoryMB: 8192}}}
	if got := d.bootMemory(m); got != 5813 {
		t.Fatalf("oversized guest boots with %d MiB", got)
	}
	// The cgroup limit follows the RAM the VM booted with, not the configured size.
	m.MemoryMB = d.bootMemory(m)
	if args := strings.Join(d.jailerArgs("ag_test", m), " "); !strings.Contains(args, fmt.Sprintf("memory.max=%d", (5813+d.cfg.MemoryOverheadMB+memoryHeadroomMB)<<20)) {
		t.Fatal(args)
	}
	m.Spec.Resources.MemoryMB = 4096
	if got := d.bootMemory(m); got != 4096 {
		t.Fatalf("a guest that fits boots with %d MiB", got)
	}
	if got := vmMemory(m); got != 5813 {
		t.Fatalf("the running VM has %d MiB", got)
	}
	m.MemoryMB = 0 // booted by a version that did not record it
	if got := vmMemory(m); got != 4096 {
		t.Fatalf("an older VM has %d MiB", got)
	}
}

func TestSoftMemoryLimit(t *testing.T) {
	d := unitDriver(t)
	m := &manifest{MemoryMB: 2048, Spec: sandbox.Spec{Resources: sandbox.Resources{CPUs: 1, MemoryMB: 4096}}}
	high := filepath.Join(d.cfg.CgroupRoot, d.jailID("ag_test"), "memory.high")
	d.softLimitMemory("ag_test", m) // cannot be set: the VM must still start
	if _, err := os.Stat(high); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Dir(high), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(high, []byte("max"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.softLimitMemory("ag_test", m)
	got, err := os.ReadFile(high)
	if err != nil {
		t.Fatal(err)
	}
	// What the VM booted with, not what is configured.
	if want := strconv.FormatInt((2048+d.cfg.MemoryOverheadMB)<<20, 10); string(got) != want {
		t.Fatalf("memory.high = %s, want %s", got, want)
	}
}

func TestSnapshotLargerThanTheHostIsNotResumed(t *testing.T) {
	d := unitDriver(t)
	d.maxGuestMB = 5813
	m := &manifest{Spec: sandbox.Spec{Resources: sandbox.Resources{CPUs: 1, MemoryMB: 8192}}}
	s := &snapshotInfo{Format: snapshotFormat, ResumeVersion: sandboxd.ResumeVersion, Sandboxd: filepath.Base(d.initrd), VCPUs: 1, MemoryMiB: 8192}
	if err := d.compatible("ag_a", m, s); err == nil || !strings.Contains(err.Error(), "machine size changed") {
		t.Fatalf("err = %v", err)
	}
}

func TestSparseDiskNeverTruncatesExisting(t *testing.T) {
	p := filepath.Join(t.TempDir(), "disk.ext4")
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid())
	if err := ensureDisk(p, 64<<20, uid, gid); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteAt([]byte("user-data"), 8<<20)
	_ = f.Close()
	if err = ensureDisk(p, 128<<20, uid, gid); err == nil {
		t.Fatal("implicitly resized existing disk")
	}
	data := make([]byte, 9)
	f, err = os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.ReadAt(data, 8<<20)
	_ = f.Close()
	if err != nil || string(data) != "user-data" {
		t.Fatalf("disk data lost: %q %v", data, err)
	}
}

func TestPIDIdentityDoesNotMatchReusedProcess(t *testing.T) {
	d := unitDriver(t)
	start, state, err := procIdentity(os.Getpid())
	if err != nil || state == "Z" || start == "" {
		t.Fatal(start, state, err)
	}
	m := &manifest{Process: process{PID: os.Getpid(), StartTime: "not-the-same-start-time"}}
	alive, err := d.running(m)
	if err != nil || alive {
		t.Fatal(alive, err)
	}
	if err = d.kill(m); err != nil {
		t.Fatal(err)
	} // must not signal this test process
}

func TestFailedCreateRollsBackOnlyFreshDisks(t *testing.T) {
	d := unitDriver(t)
	d.disk = func(path string, size int64, _, _ uint32) error {
		if strings.HasSuffix(path, "overlay.ext4") {
			return errors.New("injected disk failure")
		}
		return ensureDisk(path, size, uint32(os.Getuid()), uint32(os.Getgid()))
	}
	spec := sandbox.Spec{AgentID: "ag_rollback"}
	if _, err := d.Create(context.Background(), spec); err == nil {
		t.Fatal("injected failure ignored")
	}
	if _, err := os.Stat(d.dir("ag_rollback")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fresh files leaked: %v", err)
	}
	// A prior KeepHome disk belongs to the user, even without a manifest.
	dir := d.dir("ag_kept")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home.ext4")
	if err := ensureDisk(home, d.cfg.HomeSizeBytes, uint32(os.Getuid()), uint32(os.Getgid())); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(home, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteAt([]byte("keep"), 0)
	_ = f.Close()
	spec.AgentID = "ag_kept"
	if _, err = d.Create(context.Background(), spec); err == nil {
		t.Fatal("injected failure ignored")
	}
	data := make([]byte, 4)
	f, err = os.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.ReadAt(data, 0)
	_ = f.Close()
	if err != nil || string(data) != "keep" {
		t.Fatalf("kept home modified: %q %v", data, err)
	}
}

func TestLayersCreateRebuildAndActiveOrder(t *testing.T) {
	d := unitDriver(t)
	tmp := t.TempDir()
	mkFile := func(name string) string {
		p := filepath.Join(tmp, name)
		if err := os.WriteFile(p, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	defLayer := LayerFile{Path: mkFile("harnesses.ext4")}
	v1Layer := LayerFile{Path: mkFile("corp-v1.ext4"), Subdir: "upper"}
	v2Layer := LayerFile{Path: mkFile("corp-v2.ext4"), Subdir: "upper"}

	d.cfg.DefaultLayers = []LayerFile{defLayer}
	// Missing ResolveLayer fails cleanly.
	if _, err := d.Create(context.Background(), sandbox.Spec{AgentID: "ag_nores", Layers: []string{"corp:v1"}}); err == nil {
		t.Fatal("accepted custom layer without ResolveLayer")
	}

	resolved := map[string]LayerFile{"corp:v1": v1Layer, "corp:v2": v2Layer}
	d.cfg.ResolveLayer = func(_ context.Context, ref string) (LayerFile, error) {
		l, ok := resolved[ref]
		if !ok {
			return LayerFile{}, errors.New("unknown layer")
		}
		return l, nil
	}
	id, err := d.Create(context.Background(), sandbox.Spec{AgentID: "ag_lay", Layers: []string{"corp:v1"}})
	if err != nil {
		t.Fatal(err)
	}
	m, err := d.load(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Layers) != 1 || m.Layers[0] != v1Layer {
		t.Fatalf("manifest layers = %+v", m.Layers)
	}
	active := d.activeLayers(m)
	if len(active) != 2 || active[0] != v1Layer || active[1] != defLayer {
		t.Fatalf("active layers = %+v", active)
	}
	overlay := filepath.Join(d.dir(id), "overlay.ext4")
	before, err := os.Stat(overlay)
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]LayerFile{
		"missing":   {Path: filepath.Join(tmp, "missing.ext4")},
		"directory": {Path: tmp},
		"subdir":    {Path: v1Layer.Path, Subdir: "../upper"},
	} {
		resolved[name] = bad
		if err := d.Rebuild(context.Background(), id, sandbox.Spec{AgentID: "ag_lay", Layers: []string{name}}); err == nil {
			t.Errorf("rebuild accepted %s layer", name)
		}
	}
	privateFile := mkFile("private.ext4")
	if err := os.Chmod(privateFile, 0o640); err != nil {
		t.Fatal(err)
	}
	resolved["private"] = LayerFile{Path: privateFile}
	if err := d.Rebuild(context.Background(), id, sandbox.Spec{AgentID: "ag_lay", Layers: []string{"private"}}); err == nil {
		t.Fatal("rebuild accepted a layer unreadable by the jailer user")
	}
	after, err := os.Stat(overlay)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("failed layer resolution changed the overlay: %v", err)
	}
	if err := d.Rebuild(context.Background(), id, sandbox.Spec{AgentID: "ag_lay", Layers: []string{"corp:v2"}}); err != nil {
		t.Fatal(err)
	}
	m, err = d.load(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Layers) != 1 || m.Layers[0] != v2Layer {
		t.Fatalf("rebuilt layers = %+v", m.Layers)
	}
}

func TestStartRefusesOnlyMachinesOfACorruptImage(t *testing.T) {
	d := unitDriver(t)
	layer := filepath.Join(t.TempDir(), "harnesses.ext4")
	if err := os.WriteFile(layer, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	d.cfg.DefaultLayers = []LayerFile{{Path: layer}}
	id, err := d.Create(context.Background(), sandbox.Spec{AgentID: "ag_img"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := d.load(id)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := errors.New("corrupt image")
	for path, want := range map[string]error{m.BaseImagePath: corrupt, layer: corrupt, "/another/release.ext4": nil} {
		d.cfg.CheckImage = func(p string) error {
			if p == path {
				return corrupt
			}
			return nil
		}
		if err := d.checkImages(m); !errors.Is(err, want) {
			t.Errorf("%s corrupt: %v, want %v", path, err, want)
		}
	}
	d.cfg.CheckImage = func(string) error { return corrupt }
	if err := d.Start(context.Background(), id, sandbox.Boot{AgentID: "ag_img"}); !errors.Is(err, corrupt) {
		t.Fatalf("started from a corrupt image: %v", err)
	}
}

func TestUpdateAssetsSwapsActivePathsAndKernelIdentity(t *testing.T) {
	d := unitDriver(t)
	tmp := t.TempDir()
	newKernel := filepath.Join(tmp, "vmlinux-new")
	newBase := filepath.Join(tmp, "base-new.ext4")
	newHarnesses := filepath.Join(tmp, "harnesses-new.ext4")
	for p, content := range map[string]string{
		newKernel:    "new-kernel-bytes",
		newBase:      "new-base-bytes",
		newHarnesses: "new-harnesses-bytes",
	} {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldKernelSHA := d.hostIdentity().kernel
	if err := d.UpdateAssets(AssetUpdate{
		KernelPath:       newKernel,
		BaseImagePath:    newBase,
		DefaultLayers:    []LayerFile{{Path: newHarnesses}},
		HasDefaultLayers: true,
	}); err != nil {
		t.Fatalf("UpdateAssets: %v", err)
	}
	if d.BaseImagePath() != newBase || d.kernelPath() != newKernel {
		t.Fatalf("paths not updated: base=%q kernel=%q", d.BaseImagePath(), d.kernelPath())
	}
	if got := d.defaultLayers(); len(got) != 1 || got[0].Path != newHarnesses {
		t.Fatalf("default layers not updated: %+v", got)
	}
	if d.hostIdentity().kernel == oldKernelSHA {
		t.Fatal("kernel SHA in host identity was not updated")
	}
	// Newly created sandboxes pick up the updated base image.
	id, err := d.Create(context.Background(), sandbox.Spec{AgentID: "ag_swapped"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := d.load(id)
	if err != nil {
		t.Fatal(err)
	}
	if m.BaseImagePath != newBase {
		t.Fatalf("new sandbox base=%q, want %q", m.BaseImagePath, newBase)
	}
}
