package main

import (
	"fmt"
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
	key := filepath.Join(t.TempDir(), "custom.key")
	config := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(config, []byte(fmt.Sprintf("secrets:\n  master_key_file: %q\n", key)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTHOLD_CONFIG", config)
	archive := filepath.Join(dir, "backup.tar.gz")
	args := []string{"--out", archive}
	if err := runBackup(args); err == nil {
		t.Fatal("missing key silently skipped")
	}
	if err := os.WriteFile(key, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runBackup(args); err != nil {
		t.Fatal(err)
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if err := runRestore([]string{archive}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(key); err != nil || string(got) != "original" {
		t.Fatalf("restored key %q: %v", got, err)
	}
}
