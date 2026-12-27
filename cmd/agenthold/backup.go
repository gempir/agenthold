package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/gempir/agenthold/internal/config"
)

// backupFiles are the files of the data directory besides the database that a
// restore needs. Without master.key, secrets cannot be decrypted.
var backupFiles = []string{"egress/ca.crt", "egress/ca.key"}

// runBackup writes a .tar.gz with a consistent database snapshot, the master
// key and the egress CA. It works while the server is running.
func runBackup(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	out := fs.String("out", "", "output file (.tar.gz); default <data_dir>/backups/agenthold-<time>.tar.gz")
	_ = fs.Parse(args)
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if *out == "" {
		*out = filepath.Join(cfg.DataDir, "backups", "agenthold-"+time.Now().UTC().Format("20060102-150405")+".tar.gz")
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o700); err != nil {
		return err
	}
	// Opening the application store here would create and migrate a missing database.
	path, err := filepath.Abs(cfg.DatabasePath())
	if err != nil {
		return err
	}
	source := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(10000)"}
	db, err := sql.Open("sqlite", source.String())
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.ExecContext(context.Background(), "SELECT 1 FROM agents LIMIT 0"); err != nil {
		return fmt.Errorf("check backup source %s: %w", path, err)
	}
	tmp, err := os.MkdirTemp(filepath.Dir(*out), ".snapshot-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	snap := filepath.Join(tmp, "agenthold.db")
	if _, err := db.ExecContext(context.Background(), "VACUUM INTO ?", snap); err != nil {
		return fmt.Errorf("snapshot: %w", err)
	}

	f, err := os.OpenFile(*out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete {
			_ = f.Close()
			_ = os.Remove(*out)
		}
	}()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	add := func(src, name string) error {
		fi, err := os.Stat(src)
		if err != nil {
			return err
		}
		h, err := tar.FileInfoHeader(fi, "")
		if err != nil {
			return err
		}
		h.Name = name
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		r, err := os.Open(src)
		if err != nil {
			return err
		}
		defer r.Close()
		_, err = io.Copy(tw, r)
		return err
	}
	if err := add(snap, "agenthold.db"); err != nil {
		return err
	}
	if strings.TrimSpace(os.Getenv("AGENTHOLD_MASTER_KEY")) != "" {
		fmt.Fprintln(os.Stderr, "Back up AGENTHOLD_MASTER_KEY separately. It is not in this archive.")
	} else if err := add(cfg.Secrets.MasterKeyFile, "master.key"); err != nil {
		return fmt.Errorf("backup master key: %w", err)
	}
	for _, name := range backupFiles {
		if err := add(filepath.Join(cfg.DataDir, name), name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	complete = true
	fmt.Println(*out)
	return nil
}

// runRestore unpacks a backup into the data directory. The server must be
// stopped. Existing files are moved aside to <name>.before-restore.
func runRestore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		return errors.New("usage: agenthold restore <backup.tar.gz>")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	databasePath, err := filepath.Abs(cfg.DatabasePath())
	if err != nil {
		return err
	}
	f, err := os.Open(fs.Arg(0))
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	targets := map[string]string{"agenthold.db": databasePath, "master.key": cfg.Secrets.MasterKeyFile}
	for _, name := range backupFiles {
		targets[name] = filepath.Join(cfg.DataDir, name)
	}
	staged := map[string]string{}
	defer func() {
		for _, tmp := range staged {
			_ = os.Remove(tmp)
		}
	}()
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		dst, ok := targets[h.Name]
		if !ok || h.Typeflag != tar.TypeReg || h.Size == 0 {
			return fmt.Errorf("invalid backup entry %q", h.Name)
		}
		delete(targets, h.Name)
		dst, err = filepath.Abs(dst)
		if err != nil {
			return err
		}
		if staged[dst] != "" || dst == databasePath+"-wal" || dst == databasePath+"-shm" {
			return fmt.Errorf("conflicting restore path %s", dst)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		w, err := os.CreateTemp(filepath.Dir(dst), ".restore-*")
		if err != nil {
			return err
		}
		staged[dst] = w.Name()
		_, copyErr := io.Copy(w, tr)
		if err := errors.Join(copyErr, w.Close()); err != nil {
			return err
		}
	}
	// tar EOF can precede the gzip checksum.
	if _, err := io.Copy(io.Discard, gz); err != nil {
		return err
	}
	if staged[databasePath] == "" {
		return errors.New("backup lacks agenthold.db")
	}
	source := url.URL{Scheme: "file", Path: staged[databasePath], RawQuery: "immutable=1&mode=ro"}
	db, err := sql.Open("sqlite", source.String())
	if err != nil {
		return err
	}
	var result string
	err = db.QueryRowContext(context.Background(), "PRAGMA quick_check").Scan(&result)
	if err == nil {
		_, err = db.ExecContext(context.Background(), "SELECT 1 FROM agents LIMIT 0")
	}
	if err := errors.Join(err, db.Close()); err != nil {
		return fmt.Errorf("invalid backup database: %w", err)
	}
	if result != "ok" {
		return fmt.Errorf("invalid backup database: %s", result)
	}
	return installRestore(databasePath, staged)
}

func installRestore(database string, staged map[string]string) (err error) {
	var moved, installed []string
	defer func() {
		if err == nil {
			return
		}
		for _, dst := range installed {
			err = errors.Join(err, os.Remove(dst))
		}
		for _, dst := range moved {
			err = errors.Join(err, os.Rename(dst+".before-restore", dst))
		}
	}()
	paths := []string{database + "-wal", database + "-shm"}
	for dst := range staged {
		paths = append(paths, dst)
	}
	for _, dst := range paths {
		old := dst + ".before-restore"
		if staged[old] != "" {
			return fmt.Errorf("conflicting restore path %s", old)
		}
		info, statErr := os.Lstat(dst)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return statErr
		}
		if info.IsDir() {
			return fmt.Errorf("restore destination is a directory: %s", dst)
		}
		if err := os.Rename(dst, old); err != nil {
			return err
		}
		moved = append(moved, dst)
	}
	for dst, tmp := range staged {
		if err := os.Rename(tmp, dst); err != nil {
			return err
		}
		installed = append(installed, dst)
	}
	for _, dst := range installed {
		fmt.Println("restored", dst)
	}
	return nil
}
