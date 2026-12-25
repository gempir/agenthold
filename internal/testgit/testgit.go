// Package testgit makes git cheap to start in tests.
package testgit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// SkipXcrun puts the real git first in PATH on macOS, for this process and
// what it starts. /usr/bin/git there is a shim that looks up the active
// developer directory before it runs git, on every call; the git tests start
// hundreds. Call it from TestMain. Without the shim it changes nothing.
func SkipXcrun() {
	if runtime.GOOS != "darwin" {
		return
	}
	if p, err := exec.LookPath("git"); err != nil || p != "/usr/bin/git" {
		return
	}
	out, err := exec.CommandContext(context.Background(), "/usr/bin/xcrun", "--find", "git").Output()
	if err != nil {
		return
	}
	git := strings.TrimSpace(string(out))
	if !filepath.IsAbs(git) {
		return
	}
	_ = os.Setenv("PATH", filepath.Dir(git)+string(os.PathListSeparator)+os.Getenv("PATH"))
}
