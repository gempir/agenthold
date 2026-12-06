//go:build linux

package firecracker

import (
	"context"
	"os"
	"path/filepath"
	"syscall"

	"github.com/gempir/agenthold/internal/sandbox"
)

var (
	_ sandbox.DiskAccounter = (*Driver)(nil)
	_ sandbox.DiskSizer     = (*Driver)(nil)
)

// NewSandboxDiskBytes implements sandbox.DiskSizer: the size of a new
// machine's system and home disks together.
func (d *Driver) NewSandboxDiskBytes() uint64 {
	return uint64(max(d.cfg.OverlaySizeBytes, 0) + max(d.cfg.HomeSizeBytes, 0))
}

// AllocatedDiskBytes implements sandbox.DiskAccounter: the blocks the
// writable disks of every sandbox occupy. The files are sparse, so this is
// what they really cost, not their size. It stats the files without taking the
// driver lock.
func (d *Driver) AllocatedDiskBytes(ctx context.Context) (uint64, error) {
	dirs, err := os.ReadDir(filepath.Join(d.cfg.DataDir, "agents"))
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	var total uint64
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		for _, name := range diskNames {
			var st syscall.Stat_t
			if syscall.Stat(filepath.Join(d.cfg.DataDir, "agents", dir.Name(), name), &st) == nil && st.Blocks > 0 {
				total += uint64(st.Blocks) * 512
			}
		}
	}
	return total, nil
}

// SandboxDiskBytes implements sandbox.DiskAccounter: the blocks each
// sandbox's writable disks occupy, by sandbox id.
func (d *Driver) SandboxDiskBytes(ctx context.Context) (map[sandbox.ID]uint64, error) {
	dirs, err := os.ReadDir(filepath.Join(d.cfg.DataDir, "agents"))
	if err != nil {
		if os.IsNotExist(err) {
			return map[sandbox.ID]uint64{}, nil
		}
		return nil, err
	}
	out := make(map[sandbox.ID]uint64, len(dirs))
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !dir.IsDir() {
			continue
		}
		var total uint64
		for _, name := range diskNames {
			var st syscall.Stat_t
			if syscall.Stat(filepath.Join(d.cfg.DataDir, "agents", dir.Name(), name), &st) == nil && st.Blocks > 0 {
				total += uint64(st.Blocks) * 512
			}
		}
		out[sandbox.ID(dir.Name())] = total
	}
	return out, nil
}
