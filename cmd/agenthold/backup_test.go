package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gempir/agenthold/internal/store"
)

func backupDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AGENTHOLD_CONFIG", "")
	t.Setenv("AGENTHOLD_DATA_DIR", dir)
	t.Setenv("AGENTHOLD_MASTER_KEY", "")
	return dir
}

func TestBackupExistingDatabase(t *testing.T) {
	dir := backupDir(t)
	path := filepath.Join(dir, "agenthold.db")
	if err := runBackup(nil); err == nil {
		t.Fatal("backed up missing database")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("source created: %v", err)
	}
	st, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := runBackup(nil); err != nil {
		t.Fatal(err)
	}
}
