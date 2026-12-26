//go:build linux || darwin

package runtimeassets

import (
	"golang.org/x/sys/unix"
)

// identify describes the file at path (not what a symlink there points to).
func identify(path string) (fileID, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return fileID{}, err
	}
	boot, err := bootID()
	if err != nil {
		return fileID{}, err
	}
	return fileID{
		Size: st.Size, Mtime: st.Mtim.Nano(), Ctime: st.Ctim.Nano(),
		Inode: st.Ino, Device: uint64(st.Dev), Boot: boot, //nolint:gosec,unconvert // the type of Dev depends on the platform
	}, nil
}
