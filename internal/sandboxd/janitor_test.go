package sandboxd

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// fakeUsage counts each existing directory of sizes as that many bytes used
// of 100.
func fakeUsage(home string, base uint64, sizes map[string]uint64) diskUsage {
	return func(string) (uint64, uint64) {
		used := base
		for rel, n := range sizes {
			if _, err := os.Stat(filepath.Join(home, rel)); err == nil {
				used += n
			}
		}
		return 100, used
	}
}

func mkdirs(t *testing.T, home string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		if err := os.MkdirAll(filepath.Join(home, rel, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, rel, "sub", "f"), []byte("x"), 0o444); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTidyHomeLeavesAHomeWithRoomAlone(t *testing.T) {
	home := t.TempDir()
	mkdirs(t, home, ".cache/go-build")
	if freed := tidyHome(home, fakeUsage(home, 50, map[string]uint64{".cache/go-build": 30})); freed != nil {
		t.Fatalf("freed %v at 80%%", freed)
	}
	if _, err := os.Stat(filepath.Join(home, ".cache/go-build")); err != nil {
		t.Fatal("cache deleted below the high mark")
	}
}

func TestTidyHomeDeletesCachesUntilBelowLowMark(t *testing.T) {
	home := t.TempDir()
	mkdirs(t, home, ".cache/go-build", ".bun/install/cache", ".npm/_cacache", "work")
	sizes := map[string]uint64{".cache/go-build": 10, ".bun/install/cache": 10, ".npm/_cacache": 10, "work": 10}
	// 95% full: go-build brings it to 85, bun to 75, npm to 65 (< 70).
	freed := tidyHome(home, fakeUsage(home, 55, sizes))
	if want := []string{".cache/go-build", ".bun/install/cache", ".npm/_cacache"}; !slices.Equal(freed, want) {
		t.Fatalf("freed %v, want %v", freed, want)
	}
	if _, err := os.Stat(filepath.Join(home, "work")); err != nil {
		t.Fatal("deleted something that is not a cache")
	}
}

func TestTidyHomeStopsOnceBelowLowMark(t *testing.T) {
	home := t.TempDir()
	mkdirs(t, home, ".cache/go-build", ".bun/install/cache")
	sizes := map[string]uint64{".cache/go-build": 30, ".bun/install/cache": 5}
	freed := tidyHome(home, fakeUsage(home, 55, sizes))
	if !slices.Equal(freed, []string{".cache/go-build"}) {
		t.Fatalf("freed %v", freed)
	}
	if _, err := os.Stat(filepath.Join(home, ".bun/install/cache")); err != nil {
		t.Fatal("kept deleting after reaching the low mark")
	}
}

func TestTidyHomeDoesNotFollowSymlinks(t *testing.T) {
	home, elsewhere := t.TempDir(), t.TempDir()
	mkdirs(t, elsewhere, "precious")
	if err := os.MkdirAll(filepath.Join(home, ".cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(elsewhere, "precious"), filepath.Join(home, ".cache/go-build")); err != nil {
		t.Fatal(err)
	}
	if freed := tidyHome(home, func(string) (uint64, uint64) { return 100, 99 }); len(freed) != 0 {
		t.Fatalf("freed %v", freed)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "precious/sub/f")); err != nil {
		t.Fatal("followed a symlink out of the home")
	}
}
