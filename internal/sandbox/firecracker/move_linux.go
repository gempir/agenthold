//go:build linux

package firecracker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/gempir/agenthold/internal/diskcopy"
	"github.com/gempir/agenthold/internal/sandbox"
)

var _ sandbox.HomeMover = (*Driver)(nil)

// exportReader is the read end of an ExportHome stream. Close stops the
// export and returns once the disk is no longer read.
type exportReader struct {
	*io.PipeReader
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func (r *exportReader) Close() error {
	r.once.Do(func() {
		r.cancel()
		_ = r.PipeReader.Close()
		<-r.done
	})
	return nil
}

// ExportHome implements sandbox.HomeMover. The home disk is read without the
// driver lock held; like a Clone source, the sandbox is marked so that Start,
// Rebuild and Destroy refuse until the reader is closed. A memory snapshot is
// not exported: the machine boots cold on its new node.
func (d *Driver) ExportHome(ctx context.Context, id sandbox.ID) (sandbox.HomeExport, io.ReadCloser, error) {
	unlock, err := d.lockIdle(ctx, id)
	if err != nil {
		return sandbox.HomeExport{}, nil, err
	}
	m, err := d.load(id)
	if err == nil {
		err = d.requireStopped(m)
	}
	if err != nil {
		unlock()
		return sandbox.HomeExport{}, nil, err
	}
	d.beginClone(id)
	unlock()
	path := filepath.Join(d.dir(id), "home.ext4")
	info, err := diskcopy.Inspect(path)
	if err != nil {
		d.endClone(id)
		return sandbox.HomeExport{}, nil, err
	}
	ectx, cancel := context.WithCancel(ctx)
	pr, pw := io.Pipe()
	r := &exportReader{PipeReader: pr, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		defer d.endClone(id)
		pw.CloseWithError(diskcopy.WriteStream(ectx, path, pw))
	}()
	return sandbox.HomeExport{Size: info.Size, DataBytes: info.DataBytes}, r, nil
}

// ImportHome implements sandbox.HomeMover. The home disk is written under a
// temporary name and the system disk is provisioned fresh from this node's
// base image and the spec's layers; only the manifest, written last, makes the
// sandbox exist.
func (d *Driver) ImportHome(ctx context.Context, s sandbox.Spec, meta sandbox.HomeExport, r io.Reader, progress func(int64)) (result sandbox.ID, resultErr error) {
	if err := validateSpec(s); err != nil {
		return "", err
	}
	layers, err := d.resolveLayers(ctx, s.Layers)
	if err != nil {
		return "", err
	}
	dst := sandbox.ID(s.AgentID)
	if len(d.socket(dst)) > 107 {
		return "", errors.New("jailer API socket path exceeds 107 bytes; configure a shorter JailDir")
	}
	release, err := d.claimDestination(ctx, dst)
	if err != nil {
		return "", err
	}
	defer release()
	// Whatever exists under this id here is a leftover of an earlier move
	// away from this node (the controller places the agent elsewhere).
	if err = d.Destroy(ctx, dst, sandbox.DestroyOpts{}); err != nil {
		return "", fmt.Errorf("remove the leftover sandbox: %w", err)
	}
	dir := d.dir(dst)
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err = syncDir(filepath.Dir(dir)); err != nil {
		return "", err
	}
	defer func() {
		if resultErr != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	pending := filepath.Join(dir, "home.ext4.importing")
	info, err := diskcopy.ReadStream(ctx, r, pending, 0, progress)
	if err != nil {
		return "", fmt.Errorf("receive the home disk: %w", err)
	}
	if meta.Size > 0 && info.Size != meta.Size {
		return "", fmt.Errorf("receive the home disk: got %d bytes, expected %d", info.Size, meta.Size)
	}

	unlock, err := d.lock(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	if _, err = d.load(dst); err == nil {
		return "", fmt.Errorf("sandbox %s appeared while it was being imported", dst)
	} else if !errors.Is(err, sandbox.ErrNotFound) {
		return "", err
	}
	all, err := d.manifests()
	if err != nil {
		return "", err
	}
	used := make([]netip.Prefix, 0, len(all))
	for _, other := range all {
		used = append(used, other.Subnet)
	}
	subnet, index, err := allocate(d.cfg.NetworkPool, used)
	if err != nil {
		return "", err
	}
	m := &manifest{
		BaseImagePath: d.cfg.BaseImagePath, Layers: layers, Version: 1, Spec: s, Subnet: subnet,
		UID: d.cfg.UIDBase + index, GID: d.cfg.GIDBase + index, State: sandbox.StateCreated,
	}
	m.Spec.Env = maps.Clone(s.Env)
	m.Spec.Layers = slices.Clone(s.Layers)
	overlay, _ := capacities(d.cfg, s)
	if err = d.provisionDisk(filepath.Join(dir, "overlay.ext4"), overlay, m.UID, m.GID); err != nil {
		return "", err
	}
	if err = d.chownDisk(pending, m.UID, m.GID); err != nil {
		return "", err
	}
	if err = os.Rename(pending, filepath.Join(dir, "home.ext4")); err != nil {
		return "", err
	}
	if err = syncDir(dir); err != nil {
		return "", err
	}
	if err = d.save(dst, m); err != nil {
		return "", err
	}
	return dst, nil
}
