//go:build linux

package firecracker

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/gempir/agenthold/internal/sandbox"
)

// A home disk exported on one node and imported on another arrives intact;
// the system disk is new, from the receiving node's base.
func TestExportImportHome(t *testing.T) {
	src, dst := cloneDriver(t), cloneDriver(t)
	ctx := context.Background()
	spec := sandbox.Spec{AgentID: "ag_mv", Resources: sandbox.Resources{DiskGB: 1}}
	if _, err := src.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(src.dir("ag_mv"), "home.ext4"), 3<<20, []byte("home data"))
	writeAt(t, filepath.Join(src.dir("ag_mv"), "overlay.ext4"), 1<<20, []byte("system data"))

	meta, rc, err := src.ExportHome(ctx, "ag_mv")
	if err != nil {
		t.Fatal(err)
	}
	// The source is held while it is read.
	if err := src.Destroy(ctx, "ag_mv", sandbox.DestroyOpts{}); !errors.Is(err, errCloning) {
		t.Fatalf("destroy during export: %v", err)
	}
	var progress int64
	id, err := dst.ImportHome(ctx, spec, meta, rc, func(n int64) { progress = n })
	_ = rc.Close()
	if err != nil || id != "ag_mv" {
		t.Fatalf("import: %q %v", id, err)
	}
	if progress == 0 || progress > meta.DataBytes {
		t.Fatalf("progress %d of %d", progress, meta.DataBytes)
	}
	home := filepath.Join(dst.dir("ag_mv"), "home.ext4")
	if got := readAt(t, home, 3<<20, 9); string(got) != "home data" {
		t.Fatalf("home = %q", got)
	}
	if st, _ := os.Stat(home); st.Size() != meta.Size {
		t.Fatalf("home size %d, want %d", st.Size(), meta.Size)
	}
	if got := readAt(t, filepath.Join(dst.dir("ag_mv"), "overlay.ext4"), 1<<20, 11); string(got) == "system data" {
		t.Fatal("the system disk was copied; it must be provisioned anew")
	}
	m, err := dst.load("ag_mv")
	if err != nil || m.State != sandbox.StateCreated || m.BaseImagePath != dst.cfg.BaseImagePath || m.Fresh {
		t.Fatalf("manifest = %+v, %v", m, err)
	}
	if entries, _ := os.ReadDir(dst.dir("ag_mv")); len(entries) != 3 {
		t.Fatalf("imported dir: %v", entries)
	}
	// Released after the export: the source can go now.
	if err := src.Destroy(ctx, "ag_mv", sandbox.DestroyOpts{}); err != nil {
		t.Fatal(err)
	}
}

// An import that fails leaves nothing; one onto a leftover replaces it.
func TestImportHomeFailureAndLeftover(t *testing.T) {
	src, dst := cloneDriver(t), cloneDriver(t)
	ctx := context.Background()
	spec := sandbox.Spec{AgentID: "ag_mv", Resources: sandbox.Resources{DiskGB: 1}}
	if _, err := src.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(src.dir("ag_mv"), "home.ext4"), 0, make([]byte, 4096)) // zeros: travel as a hole
	writeAt(t, filepath.Join(src.dir("ag_mv"), "home.ext4"), 8192, []byte("data that is cut off"))
	meta, rc, err := src.ExportHome(ctx, "ag_mv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dst.ImportHome(ctx, spec, meta, io.LimitReader(rc, 40), nil); err == nil {
		t.Fatal("a truncated stream was imported")
	}
	_ = rc.Close()
	if _, err := os.Stat(dst.dir("ag_mv")); !os.IsNotExist(err) {
		t.Fatalf("failed import left %v", err)
	}

	// A leftover of an earlier move away from dst is replaced.
	if _, err := dst.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(dst.dir("ag_mv"), "home.ext4"), 0, []byte("stale"))
	writeAt(t, filepath.Join(src.dir("ag_mv"), "home.ext4"), 0, []byte("fresh"))
	meta, rc, err = src.ExportHome(ctx, "ag_mv")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if _, err := dst.ImportHome(ctx, spec, meta, rc, nil); err != nil {
		t.Fatal(err)
	}
	if got := readAt(t, filepath.Join(dst.dir("ag_mv"), "home.ext4"), 0, 5); string(got) != "fresh" {
		t.Fatalf("home = %q", got)
	}
}
