// Package store owns the SQLite database: connections, migrations and the
// sqlc-generated queries in package db.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"sync"
	"time"

	"github.com/pressly/goose/v3"
	sqliteDriver "modernc.org/sqlite" // cgo-free SQLite driver

	"github.com/gempir/agenthold/internal/store/db"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store exposes the sqlc queries. DB is available for operational queries;
// application queries belong in sqlc.
type Store struct {
	DB *sql.DB
	*db.Queries
	events    preparedDB // for InsertSessionEvent
	closeOnce sync.Once
	closeErr  error
	purge     purger
}

// Open opens (creating if needed) the SQLite database at path and migrates
// it. ":memory:" creates a private in-memory database.
func Open(ctx context.Context, path string) (*Store, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if path == "" {
		return nil, errors.New("database path must not be empty")
	}
	return openSQLite(ctx, path)
}

func openSQLite(ctx context.Context, path string) (*Store, error) {
	q := url.Values{}
	pragmas := []string{
		"busy_timeout(10000)",
		"journal_mode(WAL)",
		"foreign_keys(1)",
		"synchronous(NORMAL)",
		"temp_store(MEMORY)",
		"cache_size(-32000)",
	}
	if path != ":memory:" {
		pragmas = append(pragmas, "mmap_size(268435456)")
	}
	for _, p := range pragmas {
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	// Use URL path encoding so '#' and '?' in filenames cannot become URI
	// options and disable the connection's foreign-key or durability settings.
	if path != ":memory:" {
		var err error
		path, err = filepath.Abs(path)
		if err != nil {
			return nil, err
		}
	}
	fileURL := url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}
	if path == ":memory:" {
		fileURL = url.URL{Scheme: "file", Opaque: ":memory:", RawQuery: q.Encode()}
	}
	sqlDB, err := sql.Open("sqlite", fileURL.String())
	if err != nil {
		return nil, err
	}
	if path == ":memory:" {
		sqlDB.SetMaxOpenConns(1)
	}
	if err = sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("open SQLite database: %w", err)
	}
	if path == ":memory:" {
		if err = restoreSQLiteTemplate(ctx, sqlDB); err != nil {
			_ = sqlDB.Close()
			return nil, err
		}
	} else if err = migrate(ctx, sqlDB); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return &Store{DB: sqlDB, Queries: db.New(sqlDB), events: preparedDB{DB: sqlDB}}, nil
}

// InsertSessionEvent appends to the event log. It runs for every streamed
// event, so it prepares its statement only once: compiling it, with the
// triggers of the search index, takes longer than running it.
func (s *Store) InsertSessionEvent(ctx context.Context, arg db.InsertSessionEventParams) error {
	return db.New(&s.events).InsertSessionEvent(ctx, arg)
}

// preparedDB is a database handle for a single statement, prepared on first use.
type preparedDB struct {
	*sql.DB
	mu   sync.Mutex
	stmt *sql.Stmt
}

func (p *preparedDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	stmt, err := p.prepare(ctx, query)
	if err != nil {
		return nil, err
	}
	return stmt.ExecContext(ctx, args...)
}

func (p *preparedDB) prepare(ctx context.Context, query string) (*sql.Stmt, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stmt == nil {
		stmt, err := p.PrepareContext(ctx, query)
		if err != nil {
			return nil, err
		}
		p.stmt = stmt // closing the database closes it
	}
	return p.stmt, nil
}

// sqliteMemoryTemplate holds a once-migrated in-memory SQLite database so
// private :memory: stores clone its pages via SQLite's online backup API
// instead of re-running every migration on each test.
var sqliteMemoryTemplate struct {
	once sync.Once
	mu   sync.Mutex
	db   *sql.DB
	uri  string
	err  error
}

type sqliteRestorer interface {
	NewRestore(srcURI string) (*sqliteDriver.Backup, error)
}

func restoreSQLiteTemplate(ctx context.Context, dst *sql.DB) error {
	sqliteMemoryTemplate.once.Do(func() {
		uri := "file:agenthold_sqlite_template?mode=memory&cache=shared&_pragma=foreign_keys(1)"
		tpl, err := sql.Open("sqlite", uri)
		if err != nil {
			sqliteMemoryTemplate.err = err
			return
		}
		tpl.SetMaxOpenConns(1)
		if err := tpl.PingContext(context.Background()); err != nil {
			_ = tpl.Close()
			sqliteMemoryTemplate.err = fmt.Errorf("open SQLite template: %w", err)
			return
		}
		if err := migrate(context.Background(), tpl); err != nil {
			_ = tpl.Close()
			sqliteMemoryTemplate.err = err
			return
		}
		sqliteMemoryTemplate.db = tpl
		sqliteMemoryTemplate.uri = uri
	})
	if sqliteMemoryTemplate.err != nil {
		return sqliteMemoryTemplate.err
	}
	conn, err := dst.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	return conn.Raw(func(driverConn any) error {
		restorer, ok := driverConn.(sqliteRestorer)
		if !ok {
			return errors.New("sqlite driver connection does not support NewRestore")
		}
		sqliteMemoryTemplate.mu.Lock()
		defer sqliteMemoryTemplate.mu.Unlock()
		b, err := restorer.NewRestore(sqliteMemoryTemplate.uri)
		if err != nil {
			return fmt.Errorf("restore SQLite template: %w", err)
		}
		_, stepErr := b.Step(-1)
		finErr := b.Finish()
		return errors.Join(stepErr, finErr)
	})
}

func migrate(ctx context.Context, sqlDB *sql.DB) error {
	// Parallel work gets reserved migration numbers, so a migration
	// can arrive after a higher-numbered one was applied. Applying it late is
	// safe only while that holds: each reserved migration must be independent
	// of the lower-numbered ones that may still apply later (no dependency on
	// their tables or columns), and applied migrations are never edited.
	provider, err := goose.NewProvider(goose.DialectSQLite3, sqlDB, mustSub(migrations, "migrations"), goose.WithAllowOutofOrder(true))
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	if _, err = provider.Up(ctx); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	return nil
}

// Tx runs fn atomically, committing only if fn returns nil.
func (s *Store) Tx(ctx context.Context, fn func(q *db.Queries) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = fn(s.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

// Close closes the connection pool. It is safe to call repeatedly.
func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		s.purge.stop()
		s.closeErr = s.DB.Close()
	})
	return s.closeErr
}

// RenameAgentSessionTitle sets a session's title.
func (s *Store) RenameAgentSessionTitle(ctx context.Context, id, title string) error {
	return s.RenameSession(ctx, db.RenameSessionParams{Title: title, UpdatedAt: time.Now().Unix(), ID: id})
}

// Snapshot writes a consistent SQLite copy while the server keeps running.
// path must not exist.
func (s *Store) Snapshot(ctx context.Context, path string) error {
	_, err := s.DB.ExecContext(ctx, "VACUUM INTO ?", path)
	return err
}
