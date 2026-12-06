package storage

import (
	"database/sql"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/project"
	"github.com/gempir/agenthold/internal/store/db"
)

func TestWithin(t *testing.T) {
	for _, c := range []struct {
		cwd, p string
		want   bool
	}{
		{"projects/a/.threads/k", "projects/a/.threads/k", true},
		{"projects/a/.threads/k/demo", "projects/a/.threads/k", true},
		{"projects/a/.threads/k2", "projects/a/.threads/k", false},
		{"/home/agent/projects/a/.threads/k/demo", "projects/a/.threads/k", true},
		{"/home/agent/xprojects/a/.threads/k", "projects/a/.threads/k", false},
		{"", "projects/a", false},
	} {
		if got := within(c.cwd, c.p); got != c.want {
			t.Errorf("within(%q, %q) = %v", c.cwd, c.p, got)
		}
	}
}

func TestOwnersAndInUse(t *testing.T) {
	now := time.Unix(10_000, 0)
	settled := func(ago time.Duration) sql.NullInt64 {
		return sql.NullInt64{Int64: now.Add(-ago).Unix(), Valid: true}
	}
	ws := project.Workspace{Kind: project.WorkspaceThread, Path: "projects/a/.threads/k", Branch: "agenthold/k"}
	sessions := []db.AgentSession{
		{ID: "branch", ProjectBranch: "agenthold/k", SettledAt: settled(time.Hour)},
		{ID: "sub", Cwd: "projects/a/.threads/k/demo", SettledAt: settled(time.Hour)},
		{ID: "other", ProjectBranch: "agenthold/x", Cwd: "projects/a/.threads/x"},
	}
	owners := Owners(ws, sessions)
	if len(owners) != 2 || owners[0].ID != "branch" || owners[1].ID != "sub" {
		t.Fatalf("owners %+v", owners)
	}
	if why := InUse(owners, nil, now, 30*time.Minute); why != "" {
		t.Fatalf("settled an hour ago: %q", why)
	}
	if why := InUse(owners, nil, now, 2*time.Hour); why == "" {
		t.Fatal("within grace counts as unused")
	}
	owners[1].SettledAt = sql.NullInt64{}
	if why := InUse(owners, nil, now, 0); why != "its thread is active" {
		t.Fatalf("active: %q", why)
	}
}

func TestDiskUsageLow(t *testing.T) {
	if (DiskUsage{HomeUsed: 89, HomeTotal: 100, RootUsed: 1, RootTotal: 100}).Low() {
		t.Fatal("89% is not low")
	}
	if !(DiskUsage{HomeUsed: 1, HomeTotal: 100, RootUsed: 95, RootTotal: 100}).Low() {
		t.Fatal("a full system disk is low")
	}
	if (DiskUsage{}).Low() {
		t.Fatal("unknown is not low")
	}
}
