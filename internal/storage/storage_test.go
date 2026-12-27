package storage

import (
	"database/sql"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/project"
	"github.com/gempir/agenthold/internal/store/db"
)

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

type backgroundSession struct{ Sessions }

func (backgroundSession) Running(string) bool               { return false }
func (backgroundSession) HasBackgroundTasks(id string) bool { return id == "busy" }

func TestBackgroundTaskKeepsSettledWorkspace(t *testing.T) {
	owners := []db.AgentSession{{ID: "busy", SettledAt: sql.NullInt64{Valid: true}}}
	if InUse(owners, backgroundSession{}, time.Now(), 0) == "" {
		t.Fatal("background work ignored")
	}
}
