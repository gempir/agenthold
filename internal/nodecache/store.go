// Package nodecache implements a node-local shared artifact and build cache
// shared across all agent sandboxes on the same node, bounded by a single
// configurable disk budget (default 20 GiB).
package nodecache

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Ecosystem identifiers attributed in cache statistics and selective clearing.
const (
	EcosystemGo     = "go"
	EcosystemDocker = "docker"
	EcosystemPython = "python"
	EcosystemJS     = "js"
)

// ValidEcosystem reports whether name is a recognized cache ecosystem.
func ValidEcosystem(name string) bool {
	switch name {
	case EcosystemGo, EcosystemDocker, EcosystemPython, EcosystemJS:
		return true
	default:
		return false
	}
}

// EntryMeta describes one cached object on disk.
type EntryMeta struct {
	Key        string            `json:"key"`
	Ecosystem  string            `json:"ecosystem"`
	StatusCode int               `json:"statusCode,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	OutputID   string            `json:"outputId,omitempty"`
	Size       int64             `json:"size"`
	Immutable  bool              `json:"immutable,omitempty"`
	CreatedAt  time.Time         `json:"createdAt"`
	ExpiresAt  time.Time         `json:"expiresAt,omitempty"`
	LastUsedAt time.Time         `json:"lastUsedAt"`
}

// Expired reports whether a mutable entry's fresh TTL has elapsed at now.
func (m EntryMeta) Expired(now time.Time) bool {
	if m.Immutable || m.ExpiresAt.IsZero() {
		return false
	}
	return !now.Before(m.ExpiresAt)
}

// EcosystemStats summarizes disk usage and entry count for one ecosystem.
type EcosystemStats struct {
	UsedBytes  int64 `json:"usedBytes"`
	EntryCount int64 `json:"entryCount"`
}

// Stats reports live usage, budget, and hit/miss counters of a node's cache.
type Stats struct {
	Enabled     bool                      `json:"enabled"`
	BudgetBytes int64                     `json:"budgetBytes"`
	UsedBytes   int64                     `json:"usedBytes"`
	EntryCount  int64                     `json:"entryCount"`
	Hits        int64                     `json:"hits"`
	Misses      int64                     `json:"misses"`
	ByEcosystem map[string]EcosystemStats `json:"byEcosystem,omitempty"`
}

// ClearResult describes what a Clear operation freed.
type ClearResult struct {
	FreedBytes     int64 `json:"freedBytes"`
	RemovedEntries int64 `json:"removedEntries"`
	Cache          Stats `json:"cache"`
}

// OpenResult is an open read handle to a cached object along with its metadata.
// Callers must close File when finished.
type OpenResult struct {
	Meta EntryMeta
	File *os.File
}

type indexEntry struct {
	hash string
	meta EntryMeta
	elem *list.Element
}

// Store manages cached files on disk under a strict LRU byte budget.
// It is safe for concurrent use by multiple sandboxes.
type Store struct {
	dir         string
	budgetBytes int64
	log         *slog.Logger
	now         func() time.Time

	mu      sync.RWMutex
	entries map[string]*indexEntry // keyHash -> entry
	lru     *list.List             // front = MRU, back = LRU (*indexEntry)
	used    int64
	byEco   map[string]EcosystemStats

	hits   atomic.Int64
	misses atomic.Int64
}

// NewStore opens or creates a disk cache rooted at dir with budgetBytes.
// A budgetBytes <= 0 returns a disabled store (all operations are safe no-ops).
func NewStore(dir string, budgetBytes int64, logger *slog.Logger) (*Store, error) {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Store{
		dir:         dir,
		budgetBytes: max(budgetBytes, 0),
		log:         logger,
		now:         time.Now,
		entries:     make(map[string]*indexEntry),
		lru:         list.New(),
		byEco:       make(map[string]EcosystemStats),
	}
	if s.budgetBytes <= 0 {
		return s, nil
	}
	for _, sub := range []string{"objects", "meta", "tmp"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return nil, fmt.Errorf("nodecache mkdir %s: %w", sub, err)
		}
	}
	// Clean up incomplete temp files left by a crash.
	if tmpEntries, err := os.ReadDir(filepath.Join(dir, "tmp")); err == nil {
		for _, e := range tmpEntries {
			_ = os.RemoveAll(filepath.Join(dir, "tmp", e.Name()))
		}
	}
	if err := s.scan(); err != nil {
		return nil, err
	}
	return s, nil
}

// Enabled reports whether the store has a positive budget.
func (s *Store) Enabled() bool { return s != nil && s.budgetBytes > 0 }

// BudgetBytes returns the configured maximum size in bytes.
func (s *Store) BudgetBytes() int64 {
	if s == nil {
		return 0
	}
	return s.budgetBytes
}

// Dir returns the store's root directory.
func (s *Store) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// KeyHash returns the hex SHA-256 hash of a canonical cache key.
func KeyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func (s *Store) objectPath(hash string) string {
	return filepath.Join(s.dir, "objects", hash[:2], hash)
}

func (s *Store) metaPath(hash string) string {
	return filepath.Join(s.dir, "meta", hash[:2], hash+".json")
}

// TempFile creates a new temporary file in the store's tmp directory so it
// resides on the same filesystem for atomic rename into Commit.
func (s *Store) TempFile(prefix string) (*os.File, error) {
	if !s.Enabled() {
		return nil, errors.New("node cache is disabled")
	}
	return os.CreateTemp(filepath.Join(s.dir, "tmp"), prefix+"-*")
}

// scan rebuilds the in-memory index from disk and removes orphan objects or
// entries exceeding the current budget.
func (s *Store) scan() error {
	metaRoot := filepath.Join(s.dir, "meta")
	var loaded []indexEntry
	known := make(map[string]struct{})

	err := filepath.WalkDir(metaRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".json") {
			return nil
		}
		hash := strings.TrimSuffix(d.Name(), ".json")
		if len(hash) != 64 {
			_ = os.Remove(path)
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			_ = os.Remove(path)
			return nil
		}
		var meta EntryMeta
		if err := json.Unmarshal(raw, &meta); err != nil {
			_ = os.Remove(path)
			_ = os.Remove(s.objectPath(hash))
			return nil
		}
		fi, err := os.Stat(s.objectPath(hash))
		if err != nil || !fi.Mode().IsRegular() {
			_ = os.Remove(path)
			return nil
		}
		meta.Size = fi.Size()
		// Use meta file mtime when newer (written lazily on touch).
		if mfi, err := d.Info(); err == nil && mfi.ModTime().After(meta.LastUsedAt) {
			meta.LastUsedAt = mfi.ModTime().UTC()
		}
		if meta.LastUsedAt.IsZero() {
			meta.LastUsedAt = meta.CreatedAt
		}
		known[hash] = struct{}{}
		loaded = append(loaded, indexEntry{hash: hash, meta: meta})
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("nodecache scan meta: %w", err)
	}

	// Remove orphan object files with no metadata.
	objRoot := filepath.Join(s.dir, "objects")
	_ = filepath.WalkDir(objRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		if _, ok := known[d.Name()]; !ok {
			_ = os.Remove(path)
		}
		return nil
	})

	// Sort oldest-used first so pushing to front places MRU at front and LRU at back.
	for i := 1; i < len(loaded); i++ {
		for j := i; j > 0 && loaded[j].meta.LastUsedAt.Before(loaded[j-1].meta.LastUsedAt); j-- {
			loaded[j], loaded[j-1] = loaded[j-1], loaded[j]
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range loaded {
		e := &indexEntry{hash: loaded[i].hash, meta: loaded[i].meta}
		e.elem = s.lru.PushFront(e)
		s.entries[e.hash] = e
		s.used += e.meta.Size
		s.addEcoLocked(e.meta.Ecosystem, e.meta.Size, 1)
	}
	s.evictLocked(0)
	return nil
}

func (s *Store) addEcoLocked(eco string, deltaBytes, deltaCount int64) {
	if eco == "" {
		eco = "other"
	}
	st := s.byEco[eco]
	st.UsedBytes += deltaBytes
	st.EntryCount += deltaCount
	if st.EntryCount <= 0 || st.UsedBytes < 0 {
		delete(s.byEco, eco)
		return
	}
	s.byEco[eco] = st
}

// Open looks up key and opens the underlying object file. On miss, returns
// (nil, false). Callers inspect Meta.Expired(now) if mutable TTL applies.
// Opening holds the lock only while opening the fd so concurrent eviction or
// Clear never races with an open handle on Linux.
func (s *Store) Open(key string) (*OpenResult, bool) {
	if !s.Enabled() {
		return nil, false
	}
	hash := KeyHash(key)
	now := s.now().UTC()

	s.mu.Lock()
	e, ok := s.entries[hash]
	if !ok {
		s.mu.Unlock()
		return nil, false
	}
	f, err := os.Open(s.objectPath(hash))
	if err != nil {
		// Underlying file disappeared externally; drop stale index entry.
		s.removeLocked(e, false)
		s.mu.Unlock()
		return nil, false
	}
	touchDisk := now.Sub(e.meta.LastUsedAt) >= 5*time.Minute
	e.meta.LastUsedAt = now
	s.lru.MoveToFront(e.elem)
	metaCopy := cloneMeta(e.meta)
	s.mu.Unlock()

	if touchDisk {
		_ = os.Chtimes(s.metaPath(hash), now, now)
	}
	return &OpenResult{Meta: metaCopy, File: f}, true
}

// RecordHit increments the cache hit counter.
func (s *Store) RecordHit() {
	if s != nil {
		s.hits.Add(1)
	}
}

// RecordMiss increments the cache miss counter.
func (s *Store) RecordMiss() {
	if s != nil {
		s.misses.Add(1)
	}
}

// RefreshTTL updates ExpiresAt and optional Headers for an existing entry
// (used after a 304 Not Modified revalidation).
func (s *Store) RefreshTTL(key string, expiresAt time.Time, extraHeaders map[string]string) {
	if !s.Enabled() {
		return
	}
	hash := KeyHash(key)
	now := s.now().UTC()
	s.mu.Lock()
	e, ok := s.entries[hash]
	if !ok {
		s.mu.Unlock()
		return
	}
	e.meta.ExpiresAt = expiresAt.UTC()
	e.meta.LastUsedAt = now
	for k, v := range extraHeaders {
		if e.meta.Headers == nil {
			e.meta.Headers = make(map[string]string)
		}
		e.meta.Headers[k] = v
	}
	s.lru.MoveToFront(e.elem)
	metaCopy := cloneMeta(e.meta)
	s.mu.Unlock()

	_ = s.writeMeta(hash, metaCopy)
}

// Put writes r into the cache under meta.Key. If the object exceeds the store
// budget it is skipped without error.
func (s *Store) Put(meta EntryMeta, r io.Reader) error {
	if !s.Enabled() {
		return nil
	}
	tmp, err := s.TempFile("put")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()
	// Cap read at budgetBytes+1 so a single giant object cannot fill disk.
	n, err := io.Copy(tmp, io.LimitReader(r, s.budgetBytes+1))
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if n > s.budgetBytes {
		return nil
	}
	meta.Size = n
	if err := s.Commit(meta, tmpPath); err != nil {
		return err
	}
	keep = true
	return nil
}

// Commit atomically moves tmpPath (created via TempFile) into the cache under
// meta.Key, enforcing the LRU budget. If the object is larger than the budget
// or Commit returns an error, tmpPath is removed.
func (s *Store) Commit(meta EntryMeta, tmpPath string) error {
	if !s.Enabled() {
		_ = os.Remove(tmpPath)
		return nil
	}
	fi, err := os.Stat(tmpPath)
	if err != nil {
		return err
	}
	size := fi.Size()
	if size > s.budgetBytes {
		_ = os.Remove(tmpPath)
		return nil
	}

	hash := KeyHash(meta.Key)
	now := s.now().UTC()
	if meta.CreatedAt.IsZero() {
		meta.CreatedAt = now
	}
	meta.LastUsedAt = now
	meta.Size = size
	metaCopy := cloneMeta(meta)

	objPath := s.objectPath(hash)
	if err := os.MkdirAll(filepath.Dir(objPath), 0o755); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, objPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := s.writeMeta(hash, metaCopy); err != nil {
		_ = os.Remove(objPath)
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, ok := s.entries[hash]; ok {
		s.used -= prev.meta.Size
		s.addEcoLocked(prev.meta.Ecosystem, -prev.meta.Size, -1)
		prev.meta = metaCopy
		s.used += size
		s.addEcoLocked(metaCopy.Ecosystem, size, 1)
		s.lru.MoveToFront(prev.elem)
	} else {
		e := &indexEntry{hash: hash, meta: metaCopy}
		e.elem = s.lru.PushFront(e)
		s.entries[hash] = e
		s.used += size
		s.addEcoLocked(metaCopy.Ecosystem, size, 1)
	}
	s.evictLocked(0)
	return nil
}

func (s *Store) writeMeta(hash string, meta EntryMeta) error {
	metaPath := s.metaPath(hash)
	if err := os.MkdirAll(filepath.Dir(metaPath), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(metaPath), ".meta-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, metaPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func (s *Store) evictLocked(reserve int64) {
	limit := s.budgetBytes - reserve
	if limit < 0 {
		limit = 0
	}
	for s.used > limit && s.lru.Len() > 0 {
		back := s.lru.Back()
		if back == nil {
			break
		}
		e := back.Value.(*indexEntry)
		s.removeLocked(e, true)
	}
}

func (s *Store) removeLocked(e *indexEntry, unlink bool) {
	s.lru.Remove(e.elem)
	delete(s.entries, e.hash)
	s.used -= e.meta.Size
	if s.used < 0 {
		s.used = 0
	}
	s.addEcoLocked(e.meta.Ecosystem, -e.meta.Size, -1)
	if unlink {
		_ = os.Remove(s.metaPath(e.hash))
		_ = os.Remove(s.objectPath(e.hash))
	}
}

// Clear removes cached entries and deletes their files from disk. When
// ecosystem is empty, the entire cache is cleared; otherwise only entries
// belonging to that ecosystem are removed.
func (s *Store) Clear(ecosystem string) ClearResult {
	if !s.Enabled() {
		return ClearResult{Cache: s.Stats()}
	}
	var freed, removed int64

	s.mu.Lock()
	var toDelete []string
	for elem := s.lru.Front(); elem != nil; {
		next := elem.Next()
		e := elem.Value.(*indexEntry)
		if ecosystem == "" || e.meta.Ecosystem == ecosystem {
			freed += e.meta.Size
			removed++
			toDelete = append(toDelete, e.hash)
			s.removeLocked(e, false)
		}
		elem = next
	}
	if ecosystem == "" {
		s.hits.Store(0)
		s.misses.Store(0)
	}
	stats := s.statsLocked()
	s.mu.Unlock()

	for _, h := range toDelete {
		_ = os.Remove(s.metaPath(h))
		_ = os.Remove(s.objectPath(h))
	}
	return ClearResult{
		FreedBytes:     freed,
		RemovedEntries: removed,
		Cache:          stats,
	}
}

// Stats returns a snapshot of the cache's live metrics.
func (s *Store) Stats() Stats {
	if s == nil {
		return Stats{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.statsLocked()
}

func (s *Store) statsLocked() Stats {
	var byEco map[string]EcosystemStats
	if len(s.byEco) > 0 {
		byEco = make(map[string]EcosystemStats, len(s.byEco))
		maps.Copy(byEco, s.byEco)
	}
	return Stats{
		Enabled:     s.budgetBytes > 0,
		BudgetBytes: s.budgetBytes,
		UsedBytes:   s.used,
		EntryCount:  int64(len(s.entries)),
		Hits:        s.hits.Load(),
		Misses:      s.misses.Load(),
		ByEcosystem: byEco,
	}
}

func cloneMeta(m EntryMeta) EntryMeta {
	if len(m.Headers) > 0 {
		m.Headers = maps.Clone(m.Headers)
	}
	return m
}
