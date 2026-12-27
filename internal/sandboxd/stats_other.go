//go:build !linux

package sandboxd

func cgroupNonServiceStats() (uint64, int, bool) { return 0, 0, false }
