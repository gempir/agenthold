package storage

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/gempir/agenthold/internal/tunnel"
)

// Cache is a directory of a home that tools fill and refill on their own:
// clearing it frees disk and costs a download or rebuild later.
type Cache struct {
	ID   string
	Name string
	Path string // relative to the home
}

// Caches are the caches the storage page offers to clear.
var Caches = []Cache{
	{ID: "go-build", Name: "Go build cache", Path: ".cache/go-build"},
	{ID: "go-mod", Name: "Go modules", Path: "go/pkg/mod"},
	{ID: "npm", Name: "npm", Path: ".npm/_cacache"},
	{ID: "bun", Name: "Bun", Path: ".bun/install/cache"},
	{ID: "pnpm", Name: "pnpm store", Path: ".local/share/pnpm/store"},
	{ID: "yarn", Name: "Yarn", Path: ".cache/yarn"},
	{ID: "pip", Name: "pip", Path: ".cache/pip"},
	{ID: "uv", Name: "uv", Path: ".cache/uv"},
	{ID: "cargo", Name: "Cargo registry", Path: ".cargo/registry"},
	{ID: "playwright", Name: "Playwright browsers", Path: ".cache/ms-playwright"},
	{ID: "gradle", Name: "Gradle", Path: ".gradle/caches"},
	{ID: "maven", Name: "Maven", Path: ".m2/repository"},
}

// CacheByID returns the cache with the id.
func CacheByID(id string) (Cache, bool) {
	for _, c := range Caches {
		if c.ID == id {
			return c, true
		}
	}
	return Cache{}, false
}

// Sizes returns the disk each path (relative to the home) takes, in bytes;
// paths that do not exist are left out. One du over all of them, bounded in
// time: a path du could not finish is left out too.
func Sizes(ctx context.Context, ts *tunnel.Session, paths []string) (map[string]int64, error) {
	out := map[string]int64{}
	if len(paths) == 0 {
		return out, nil
	}
	// du -x stays on the home's disk; -s one line per argument. Missing paths
	// make du complain and exit 1, which is fine.
	script := `for p in "$@"; do [ -e "$p" ] && printf '%s\0' "$p"; done | xargs -0 -r du -skx -- 2>/dev/null; true`
	argv := append([]string{"sh", "-c", script, "sh"}, paths...)
	r, err := ts.Exec(ctx, argv, "", nil, 60, 1<<20)
	if err != nil {
		return nil, err
	}
	if r.TimedOut {
		return out, errors.New("measuring took too long")
	}
	for _, l := range strings.Split(r.Output, "\n") {
		kb, p, ok := strings.Cut(l, "\t")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(kb), 10, 64)
		if err != nil {
			continue
		}
		out[path.Clean(p)] = n << 10
	}
	return out, nil
}

// Clear empties a cache directory. Some (the Go module cache) are read-only
// on purpose, so write permission is restored first.
func Clear(ctx context.Context, ts *tunnel.Session, c Cache) error {
	script := `[ -e "$1" ] || exit 0; chmod -R u+w -- "$1" 2>/dev/null; rm -rf -- "$1"`
	r, err := ts.Exec(ctx, []string{"sh", "-c", script, "sh", c.Path}, "", nil, 300, 64<<10)
	if err != nil {
		return err
	}
	if r.TimedOut {
		return fmt.Errorf("clearing %s took too long", c.Name)
	}
	if r.ExitCode != 0 {
		return fmt.Errorf("clearing %s failed: %s", c.Name, strings.TrimSpace(r.Output))
	}
	return nil
}
