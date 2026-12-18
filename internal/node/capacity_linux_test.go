//go:build linux

package node

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseMemAvailable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, input string
		want        uint64
		invalid     bool
	}{
		{"normal", "MemTotal: 999 kB\nMemAvailable: 12345 kB\n", 12345 * 1024, false},
		{"zero", "MemAvailable: 0 kB\n", 0, false},
		{"missing", "MemFree: 999 kB\n", 0, true},
		{"bad number", "MemAvailable: nope kB\n", 0, true},
		{"bad unit", "MemAvailable: 42 MB\n", 0, true},
		{"overflow", "MemAvailable: 18014398509481984 kB\n", 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseMemAvailable(strings.NewReader(tc.input))
			if (err != nil) != tc.invalid || (!tc.invalid && got != tc.want) {
				t.Fatalf("got %d, %v; want %d invalid=%v", got, err, tc.want, tc.invalid)
			}
		})
	}
}

func TestParseMemTotal(t *testing.T) {
	t.Parallel()
	got, err := parseMemTotal(strings.NewReader("MemTotal: 2048 kB\nMemAvailable: 12 kB\n"))
	if err != nil || got != 2048*1024 {
		t.Fatalf("got %d, %v", got, err)
	}
	if _, err := parseMemTotal(strings.NewReader("MemFree: 1 kB\n")); err == nil {
		t.Fatal("missing MemTotal accepted")
	}
	if _, err := parseMemTotal(strings.NewReader("MemTotal: 1 MB\n")); err == nil {
		t.Fatal("bad unit accepted")
	}
}

func TestMemAvailableFallback(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "meminfo")
	calls := 0
	fallback := func() (uint64, error) { calls++; return 321, nil }
	got, err := readLinuxAvailableMemory(path, fallback)
	if err != nil || got != 321 || calls != 1 {
		t.Fatalf("missing file: %d %v calls %d", got, err, calls)
	}
	if err := os.WriteFile(path, []byte("MemAvailable: bad kB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = readLinuxAvailableMemory(path, fallback)
	if err != nil || got != 321 || calls != 2 {
		t.Fatalf("invalid value: %d %v calls %d", got, err, calls)
	}
	if err := os.WriteFile(path, []byte("MemAvailable: 5 kB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = readLinuxAvailableMemory(path, fallback)
	if err != nil || got != 5120 || calls != 2 {
		t.Fatalf("valid value: %d %v calls %d", got, err, calls)
	}
	sentinel := errors.New("sysinfo unavailable")
	_, err = readLinuxAvailableMemory(filepath.Join(dir, "missing"), func() (uint64, error) { return 0, sentinel })
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
}

func TestParseCPUStat(t *testing.T) {
	// user=100 nice=10 system=40 idle=800 iowait=50 irq=0 softirq=0 steal=0 guest=20 guest_nice=5
	// total excludes guest/guest_nice -> 1000; busy excludes idle/iowait -> 150.
	busy, total, ok := parseCPUStat(strings.NewReader("cpu  100 10 40 800 50 0 0 0 20 5\ncpu0 50 5 20 400 25 0 0 0 10 2\n"))
	if !ok || busy != 150 || total != 1000 {
		t.Fatalf("parseCPUStat = (%d, %d, %v), want (150, 1000, true)", busy, total, ok)
	}
	if _, _, ok := parseCPUStat(strings.NewReader("intr 1 2 3\n")); ok {
		t.Fatal("expected ok=false when cpu line missing")
	}
}
