//go:build !linux

package sandboxd

import "github.com/gempir/agenthold/internal/tunnel"

// addUsage reports nothing: live usage needs procfs.
func addUsage(*tunnel.Stats, string) {}

// fsUsage reports nothing: the janitor needs statfs.
func fsUsage(string) (total, used uint64) { return 0, 0 }

// fsFullness reports nothing: the janitor needs statfs.
func fsFullness(string) float64 { return 0 }
