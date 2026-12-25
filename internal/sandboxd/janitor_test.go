package sandboxd

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// fakeFullness counts each existing directory of sizes as that many percent
// of the home.
func fakeFullness(home string, base float64, sizes map[string]float64) diskFullness {
	return func(string) float64 {
		used := base
		for rel, n := range sizes {
			if _, err := os.Stat(filepath.Join(home, rel)); err == nil {
				used += n
			}
		}
		return used / 100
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

func TestTidyHomeDeletesCachesUntilBelowLowMark(t *testing.T) {
	home := t.TempDir()
	mkdirs(t, home, ".cache/go-build", ".bun/install/cache", ".npm/_cacache", "work")
	sizes := map[string]float64{".cache/go-build": 10, ".bun/install/cache": 10, ".npm/_cacache": 10, "work": 10}
	// 95% full: go-build brings it to 85, bun to 75, npm to 65 (< 70).
	freed := tidyHome(home, fakeFullness(home, 55, sizes))
	if want := []string{".cache/go-build", ".bun/install/cache", ".npm/_cacache"}; !slices.Equal(freed, want) {
		t.Fatalf("freed %v, want %v", freed, want)
	}
	if _, err := os.Stat(filepath.Join(home, "work")); err != nil {
		t.Fatal("deleted something that is not a cache")
	}
}

func TestTidyHomeDeletesReadOnlyGoModCacheAsLastResort(t *testing.T) {
	home := t.TempDir()
	modDir := filepath.Join(home, "go/pkg/mod/example.com/pkg@v1.0.0")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module example.com/pkg\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	// Simulate Go's read-only module cache directories (0555).
	if err := os.Chmod(modDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(modDir, 0o755) })

	sizes := map[string]float64{"go/pkg/mod": 30}
	freed := tidyHome(home, fakeFullness(home, 60, sizes))
	if want := []string{"go/pkg/mod"}; !slices.Equal(freed, want) {
		t.Fatalf("freed %v, want %v", freed, want)
	}
	if _, err := os.Stat(filepath.Join(home, "go/pkg/mod")); !os.IsNotExist(err) {
		t.Fatalf("read-only go/pkg/mod still exists: %v", err)
	}
}

func TestTidyHomeDoesNotFollowSymlinks(t *testing.T) {
	home, elsewhere := t.TempDir(), t.TempDir()
	mkdirs(t, elsewhere, "precious", "parent/go-build")
	if err := os.MkdirAll(filepath.Join(home, ".cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Leaf symlink: .cache/go-build -> elsewhere/precious
	if err := os.Symlink(filepath.Join(elsewhere, "precious"), filepath.Join(home, ".cache/go-build")); err != nil {
		t.Fatal(err)
	}
	// Intermediate parent symlink: .bun -> elsewhere/parent
	if err := os.Symlink(filepath.Join(elsewhere, "parent"), filepath.Join(home, ".bun")); err != nil {
		t.Fatal(err)
	}
	mkdirs(t, elsewhere, "parent/install/cache")
	if freed := tidyHome(home, func(string) float64 { return 0.99 }); len(freed) != 0 {
		t.Fatalf("freed %v", freed)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "precious/sub/f")); err != nil {
		t.Fatal("followed a leaf symlink out of the home")
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "parent/install/cache/sub/f")); err != nil {
		t.Fatal("followed an intermediate symlink out of the home")
	}
}
