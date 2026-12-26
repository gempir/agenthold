package sandboxd_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/sandboxd"
	"github.com/gempir/agenthold/internal/tunnel"
)

// racyRepo makes a repository whose index is as old as its files.
func racyRepo(t *testing.T) (d *sandboxd.Daemon, repo, index string) {
	t.Helper()
	requireGit(t)
	home := t.TempDir()
	d, err := sandboxd.New(sandboxd.Config{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	repo = filepath.Join(home, "it's a repo")
	gitT(t, home, "init", "-q", "-b", "main", repo)
	commit(t, repo, "a.txt", "one\n")
	index = filepath.Join(repo, ".git", "index")
	sameTime(t, filepath.Join(repo, "a.txt"), index)
	return d, repo, index
}

// sameTime gives the files one modification time, some time ago.
func sameTime(t *testing.T, files ...string) {
	t.Helper()
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	for _, f := range files {
		if err := os.Chtimes(f, at, at); err != nil {
			t.Fatal(err)
		}
	}
}

func stat(t *testing.T, p string) os.FileInfo {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi
}

func noLeftovers(t *testing.T, index string) {
	t.Helper()
	if m, _ := filepath.Glob(index + ".*"); len(m) > 0 {
		t.Fatalf("left behind: %v", m)
	}
}

func TestRefreshIndex(t *testing.T) {
	t.Parallel()
	d, repo, index := racyRepo(t)
	// No hook runs, a file changed without a trace in its size or time is
	// still found, and other changes do not stop the refresh.
	ran := filepath.Join(repo, ".git", "ran")
	hook := filepath.Join(repo, ".git", "hooks", "post-index-change")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+strings.ReplaceAll(ran, "'", `'\''`)+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sameTime(t, filepath.Join(repo, "a.txt"))
	old := stat(t, index)
	if err := d.RefreshIndex(t.Context(), repo); err != nil {
		t.Fatal(err)
	}
	if fi := stat(t, index); !fi.ModTime().After(old.ModTime()) || fi.Mode() != old.Mode() {
		t.Fatalf("index not rewritten: %v %v", fi.ModTime(), fi.Mode())
	}
	noLeftovers(t, index)
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("a hook ran")
	}
	if out := gitT(t, repo, "status", "--porcelain"); out != " M a.txt\n" {
		t.Fatalf("status = %q", out)
	}
}

func TestRefreshIndexLeavesABusyIndexAlone(t *testing.T) {
	t.Parallel()
	d, repo, index := racyRepo(t)
	old := stat(t, index)

	// Another git holds the lock.
	lock := index + ".lock"
	if err := os.WriteFile(lock, []byte("theirs"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := d.RefreshIndex(t.Context(), repo); err == nil {
		t.Fatal("refreshed a locked index")
	}
	if b, err := os.ReadFile(lock); err != nil || string(b) != "theirs" {
		t.Fatalf("lock = %q %v", b, err)
	}
	if !os.SameFile(old, stat(t, index)) {
		t.Fatal("index replaced")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	noLeftovers(t, index)

	// Another git writes the index during the refresh (from a clean filter,
	// which git runs to compare the file).
	commit(t, repo, ".gitattributes", "*.txt filter=other\n")
	sameTime(t, filepath.Join(repo, "a.txt"), index)
	gitT(t, repo, "config", "filter.other.clean", "cp .git/index .git/theirs && mv .git/theirs .git/index && cat")
	old = stat(t, index)
	if err := d.RefreshIndex(t.Context(), repo); err == nil {
		t.Fatal("replaced an index changed meanwhile")
	}
	if fi := stat(t, index); os.SameFile(old, fi) || fi.Size() != old.Size() {
		t.Fatal("their index is gone")
	}
	noLeftovers(t, index)
}

func TestCloneAndWorktreeGetAFreshIndex(t *testing.T) {
	t.Parallel()
	requireGit(t)
	s, home := setup(t)
	gitReq(t, s, tunnel.GitRequest{Action: tunnel.GitClone, URL: newOrigin(t), Path: "repo"})
	gitReq(t, s, tunnel.GitRequest{Action: tunnel.GitWorktreeAdd, Path: "repo", Branch: "wt", Create: true, WorktreePath: "wt"})
	indexes := []string{filepath.Join(home, "repo/.git/index"), filepath.Join(home, "repo/.git/worktrees/wt/index")}
	old := []os.FileInfo{stat(t, indexes[0]), stat(t, indexes[1])}
	deadline := time.Now().Add(20 * time.Second)
	for i, index := range indexes {
		for os.SameFile(old[i], stat(t, index)) {
			if time.Now().After(deadline) {
				t.Fatalf("%s was not refreshed", index)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}
