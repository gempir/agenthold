package nodecache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStoreLRUBudgetAndReopen(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	st, err := NewStore(dir, 100, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	st.now = func() time.Time { return now }

	put := func(key, eco string, size int) {
		t.Helper()
		err := st.Put(EntryMeta{Key: key, Ecosystem: eco, Immutable: true}, bytes.NewReader(bytes.Repeat([]byte("a"), size)))
		if err != nil {
			t.Fatalf("Put(%s): %v", key, err)
		}
		now = now.Add(time.Second)
	}

	put("k1", EcosystemGo, 40)
	put("k2", EcosystemPython, 40)

	// Touch k1 so k2 becomes the LRU entry.
	opened, ok := st.Open("k1")
	if !ok {
		t.Fatal("expected k1 hit")
	}
	_ = opened.File.Close()
	now = now.Add(time.Second)

	// Inserting k3 (40 bytes) exceeds 100 bytes -> must evict k2 (not k1).
	put("k3", EcosystemJS, 40)

	if _, ok := st.Open("k2"); ok {
		t.Fatal("expected k2 to be evicted")
	}
	if r, ok := st.Open("k1"); !ok {
		t.Fatal("expected k1 to remain")
	} else {
		_ = r.File.Close()
	}
	if r, ok := st.Open("k3"); !ok {
		t.Fatal("expected k3 to remain")
	} else {
		_ = r.File.Close()
	}

	stats := st.Stats()
	if !stats.Enabled || stats.BudgetBytes != 100 || stats.UsedBytes != 80 || stats.EntryCount != 2 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if stats.ByEcosystem[EcosystemGo].UsedBytes != 40 || stats.ByEcosystem[EcosystemJS].UsedBytes != 40 {
		t.Fatalf("unexpected ecosystem breakdown: %+v", stats.ByEcosystem)
	}

	// Oversized object (> budget) is silently skipped without evicting valid entries.
	put("huge", EcosystemDocker, 200)
	if _, ok := st.Open("huge"); ok {
		t.Fatal("expected huge object not to be cached")
	}
	if st.Stats().UsedBytes != 80 {
		t.Fatalf("expected existing entries untouched after oversized put, got %d", st.Stats().UsedBytes)
	}

	// Reopening from disk preserves entries and removes orphan objects.
	orphan := filepath.Join(dir, "objects", "ff", strings.Repeat("f", 64))
	if err := os.MkdirAll(filepath.Dir(orphan), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphan, []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}

	st2, err := NewStore(dir, 100, nil)
	if err != nil {
		t.Fatalf("reopen NewStore: %v", err)
	}
	if st2.Stats().UsedBytes != 80 || st2.Stats().EntryCount != 2 {
		t.Fatalf("unexpected reopened stats: %+v", st2.Stats())
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("expected orphan object removed, err=%v", err)
	}
}

func TestStoreClearAndConcurrentReads(t *testing.T) {
	st, err := NewStore(t.TempDir(), 10<<20, nil)
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("hello-cache-"), 1024)
	if err := st.Put(EntryMeta{Key: "go-1", Ecosystem: EcosystemGo, Immutable: true}, bytes.NewReader(payload)); err != nil {
		t.Fatal(err)
	}
	if err := st.Put(EntryMeta{Key: "py-1", Ecosystem: EcosystemPython, Immutable: true}, bytes.NewReader(payload)); err != nil {
		t.Fatal(err)
	}

	// Open handle stays readable even while Clear runs concurrently.
	opened, ok := st.Open("go-1")
	if !ok {
		t.Fatal("expected go-1 hit")
	}
	res := st.Clear(EcosystemGo)
	if res.RemovedEntries != 1 || res.FreedBytes != int64(len(payload)) {
		t.Fatalf("unexpected selective clear result: %+v", res)
	}
	if res.Cache.EntryCount != 1 || res.Cache.ByEcosystem[EcosystemPython].EntryCount != 1 {
		t.Fatalf("expected python entry retained: %+v", res.Cache)
	}
	got, err := io.ReadAll(opened.File)
	_ = opened.File.Close()
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("open file corrupted by concurrent clear: err=%v len=%d", err, len(got))
	}

	all := st.Clear("")
	if all.RemovedEntries != 1 || all.Cache.UsedBytes != 0 || all.Cache.EntryCount != 0 {
		t.Fatalf("unexpected full clear result: %+v", all)
	}

	// Disabled store is a safe no-op.
	disabled, err := NewStore(t.TempDir(), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if disabled.Enabled() {
		t.Fatal("expected disabled store")
	}
	if err := disabled.Put(EntryMeta{Key: "x", Ecosystem: EcosystemGo}, strings.NewReader("abc")); err != nil {
		t.Fatalf("disabled Put: %v", err)
	}
	if _, ok := disabled.Open("x"); ok {
		t.Fatal("disabled Open should miss")
	}
}

func TestPolicyMatchesAllEcosystems(t *testing.T) {
	digest := strings.Repeat("a1", 32)
	cases := []struct {
		name      string
		rawURL    string
		accept    string
		wantOK    bool
		wantEco   string
		wantImmut bool
		wantHash  string
	}{
		{"go zip", "https://proxy.golang.org/golang.org/x/sys/@v/v0.50.0.zip", "", true, EcosystemGo, true, ""},
		{"go list", "https://proxy.golang.org/golang.org/x/sys/@v/list", "", true, EcosystemGo, false, ""},
		{"go sumdb", "https://sum.golang.org/lookup/golang.org/x/sys@v0.50.0", "", true, EcosystemGo, true, ""},
		{"go toolchain", "https://go.dev/dl/go1.26.11.linux-amd64.tar.gz", "", true, EcosystemGo, true, ""},
		{"pypi wheel", "https://files.pythonhosted.org/packages/ab/cd/requests-2.32.3-py3-none-any.whl", "", true, EcosystemPython, true, ""},
		{"pypi simple", "https://pypi.org/simple/requests/", "application/vnd.pypi.simple.v1+json", true, EcosystemPython, false, ""},
		{"python ftp", "https://www.python.org/ftp/python/3.13.2/Python-3.13.2.tar.xz", "", true, EcosystemPython, true, ""},
		{"npm tarball", "https://registry.npmjs.org/react/-/react-19.0.0.tgz", "", true, EcosystemJS, true, ""},
		{"yarn tarball", "https://registry.yarnpkg.com/react/-/react-19.0.0.tgz", "", true, EcosystemJS, true, ""},
		{"npm packument", "https://registry.npmjs.org/react", "application/vnd.npm.install-v1+json", true, EcosystemJS, false, ""},
		{"npm search excluded", "https://registry.npmjs.org/-/v1/search?text=react", "", false, "", false, ""},
		{"nodejs dist", "https://nodejs.org/dist/v22.14.0/node-v22.14.0-linux-x64.tar.xz", "", true, EcosystemJS, true, ""},
		{"docker cloudflare cdn", "https://production.cloudflare.docker.com/registry-v2/docker/registry/v2/blobs/sha256/a1/" + digest + "/data?expires=123&sig=xyz", "", true, EcosystemDocker, true, digest},
		{"ghcr cdn", "https://pkg-containers.githubusercontent.com/ghcr1/blobs/sha256:" + digest + "?se=2026&sig=abc", "", true, EcosystemDocker, true, digest},
		{"docker manifest by digest", "https://registry-1.docker.io/v2/library/alpine/manifests/sha256:" + digest, "application/vnd.oci.image.manifest.v1+json", true, EcosystemDocker, true, digest},
		{"docker mutable tag skipped", "https://registry-1.docker.io/v2/library/alpine/manifests/latest", "", false, "", false, ""},
		{"random host skipped", "https://example.com/file.zip", "", false, "", false, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.rawURL)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantOK && !HandlesHost(u.Hostname()) {
				t.Fatalf("HandlesHost(%q) = false, want true", u.Hostname())
			}
			hdr := http.Header{}
			if tc.accept != "" {
				hdr.Set("Accept", tc.accept)
			}
			rule, ok := Match(u.Hostname(), u, hdr)
			if ok != tc.wantOK {
				t.Fatalf("Match(%q) ok=%v, want %v (rule=%+v)", tc.rawURL, ok, tc.wantOK, rule)
			}
			if !ok {
				return
			}
			if rule.Ecosystem != tc.wantEco || rule.Immutable != tc.wantImmut || rule.VerifySHA256 != tc.wantHash {
				t.Fatalf("unexpected rule: %+v", rule)
			}
		})
	}

	// Signed Docker CDN URLs with different query tokens share the exact same canonical key.
	u1, _ := url.Parse("https://production.cloudflare.docker.com/registry-v2/docker/registry/v2/blobs/sha256/a1/" + digest + "/data?sig=agent1")
	u2, _ := url.Parse("https://pkg-containers.githubusercontent.com/ghcr1/blobs/sha256:" + digest + "?sig=agent2")
	r1, ok1 := Match(u1.Hostname(), u1, http.Header{})
	r2, ok2 := Match(u2.Hostname(), u2, http.Header{})
	if !ok1 || !ok2 || r1.Key != r2.Key {
		t.Fatalf("expected identical docker blob key across CDNs: %q vs %q", r1.Key, r2.Key)
	}

	// npm and yarn tarballs share the same canonical key across bun/npm/pnpm.
	un, _ := url.Parse("https://registry.npmjs.org/lodash/-/lodash-4.17.21.tgz")
	uy, _ := url.Parse("https://registry.yarnpkg.com/lodash/-/lodash-4.17.21.tgz")
	rn, _ := Match(un.Hostname(), un, http.Header{})
	ry, _ := Match(uy.Hostname(), uy, http.Header{})
	if rn.Key != ry.Key {
		t.Fatalf("expected shared npm/yarn tarball key: %q vs %q", rn.Key, ry.Key)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHTTPCacheImmutableRangeRevalidateAndDigestVerify(t *testing.T) {
	st, err := NewStore(t.TempDir(), 10<<20, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }
	hc := NewHTTPCache(st)
	hc.now = func() time.Time { return now }

	// 1. Immutable wheel: first request MISS, second HIT, third Range request HIT (206).
	wheelBody := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	var wheelCalls atomic.Int32
	wheelTransport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		wheelCalls.Add(1)
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        http.Header{"Content-Type": {"application/octet-stream"}},
			ContentLength: int64(len(wheelBody)),
			Body:          io.NopCloser(bytes.NewReader(wheelBody)),
		}, nil
	})

	doReq := func(host, path string, hdr http.Header, tr http.RoundTripper) (*httptest.ResponseRecorder, bool, string) {
		req := httptest.NewRequest(http.MethodGet, "https://"+host+path, nil)
		for k, v := range hdr {
			req.Header[k] = v
		}
		rec := httptest.NewRecorder()
		handled, _, cacheRes := hc.ServeHTTP(rec, req, "https", host, 443, tr)
		return rec, handled, cacheRes
	}

	rec, handled, res := doReq("files.pythonhosted.org", "/packages/ab/demo-1.0.whl", nil, wheelTransport)
	if !handled || res != "MISS" || rec.Code != 200 || rec.Body.String() != string(wheelBody) {
		t.Fatalf("first wheel fetch: handled=%v res=%s code=%d body=%q", handled, res, rec.Code, rec.Body.String())
	}

	rec, handled, res = doReq("files.pythonhosted.org", "/packages/ab/demo-1.0.whl", nil, wheelTransport)
	if !handled || res != "HIT" || rec.Code != 200 || rec.Body.String() != string(wheelBody) || wheelCalls.Load() != 1 {
		t.Fatalf("second wheel fetch: handled=%v res=%s code=%d calls=%d", handled, res, rec.Code, wheelCalls.Load())
	}

	// Range request on cached wheel (used by uv to read ZIP metadata).
	rec, handled, res = doReq("files.pythonhosted.org", "/packages/ab/demo-1.0.whl", http.Header{"Range": {"bytes=10-15"}}, wheelTransport)
	if !handled || res != "HIT" || rec.Code != http.StatusPartialContent || rec.Body.String() != "abcdef" {
		t.Fatalf("range wheel fetch: handled=%v res=%s code=%d body=%q", handled, res, rec.Code, rec.Body.String())
	}

	// 2. Mutable metadata with ETag conditional revalidation.
	var metaCalls atomic.Int32
	metaTransport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		metaCalls.Add(1)
		if r.Header.Get("If-None-Match") == `"v1"` {
			return &http.Response{
				StatusCode: http.StatusNotModified,
				Header:     http.Header{"Etag": {`"v1"`}},
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		}
		body := `{"name":"react"}`
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        http.Header{"Content-Type": {"application/json"}, "Etag": {`"v1"`}},
			ContentLength: int64(len(body)),
			Body:          io.NopCloser(strings.NewReader(body)),
		}, nil
	})

	rec, handled, res = doReq("registry.npmjs.org", "/react", nil, metaTransport)
	if !handled || res != "MISS" || rec.Code != 200 {
		t.Fatalf("meta miss: handled=%v res=%s code=%d", handled, res, rec.Code)
	}
	// Within TTL: served from cache with no upstream call.
	now = now.Add(time.Minute)
	_, handled, res = doReq("registry.npmjs.org", "/react", nil, metaTransport)
	if !handled || res != "HIT" || metaCalls.Load() != 1 {
		t.Fatalf("meta fresh hit: handled=%v res=%s calls=%d", handled, res, metaCalls.Load())
	}
	// After TTL: conditional revalidation returns 304 -> REVALIDATED and serves cached body.
	now = now.Add(5 * time.Minute)
	rec, handled, res = doReq("registry.npmjs.org", "/react", nil, metaTransport)
	if !handled || res != "REVALIDATED" || rec.Code != 200 || rec.Body.String() != `{"name":"react"}` || metaCalls.Load() != 2 {
		t.Fatalf("meta revalidate: handled=%v res=%s code=%d body=%q calls=%d", handled, res, rec.Code, rec.Body.String(), metaCalls.Load())
	}

	// 3. Authenticated request always bypasses cache.
	_, handled, _ = doReq("registry.npmjs.org", "/react", http.Header{"Authorization": {"Bearer secret"}}, metaTransport)
	if handled {
		t.Fatal("expected authenticated request to bypass cache")
	}

	// 4. Docker blob digest mismatch is NOT cached; valid digest IS cached.
	goodBlob := []byte("valid-oci-layer-bytes")
	sum := sha256.Sum256(goodBlob)
	goodDigest := hex.EncodeToString(sum[:])

	badTransport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		corrupt := []byte("corrupted-bytes")
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        http.Header{},
			ContentLength: int64(len(corrupt)),
			Body:          io.NopCloser(bytes.NewReader(corrupt)),
		}, nil
	})
	_, handled, res = doReq("pkg-containers.githubusercontent.com", "/ghcr1/blobs/sha256:"+goodDigest+"?sig=1", nil, badTransport)
	if !handled || res != "MISS" {
		t.Fatalf("corrupt blob fetch: handled=%v res=%s", handled, res)
	}
	if _, ok := st.Open("http/docker/blob/sha256:" + goodDigest); ok {
		t.Fatal("corrupted blob must not be committed to cache")
	}

	goodTransport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        http.Header{},
			ContentLength: int64(len(goodBlob)),
			Body:          io.NopCloser(bytes.NewReader(goodBlob)),
		}, nil
	})
	rec, handled, res = doReq("pkg-containers.githubusercontent.com", "/ghcr1/blobs/sha256:"+goodDigest+"?sig=2", nil, goodTransport)
	if !handled || res != "MISS" || rec.Body.String() != string(goodBlob) {
		t.Fatalf("good blob miss: handled=%v res=%s", handled, res)
	}
	// Second agent with a different signed URL hits the exact same cached blob!
	rec, handled, res = doReq("production.cloudflare.docker.com", "/registry-v2/docker/registry/v2/blobs/sha256/"+goodDigest[:2]+"/"+goodDigest+"/data?sig=agent2", nil, badTransport)
	if !handled || res != "HIT" || rec.Body.String() != string(goodBlob) {
		t.Fatalf("second agent docker blob hit: handled=%v res=%s body=%q", handled, res, rec.Body.String())
	}
}

func TestServerGoCacheAndPythonMirror(t *testing.T) {
	st, err := NewStore(t.TempDir(), 10<<20, nil)
	if err != nil {
		t.Fatal(err)
	}
	var mirrorHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirrorHits.Add(1)
		if r.URL.Path == "/20260101/cpython-3.13.tar.gz" {
			_, _ = w.Write([]byte("fake-python-tarball"))
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()

	var allow atomic.Bool
	allow.Store(true)
	srv := &Server{
		Store: st,
		AllowSource: func(_ context.Context, ip netip.Addr) bool {
			return allow.Load()
		},
		PythonBase: upstream.URL,
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	actionID := strings.Repeat("ab", 32)
	outputID := strings.Repeat("cd", 32)

	// Go cache miss -> 404
	resp, err := http.Get(ts.URL + "/v1/gocache/" + actionID)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on miss, got %d", resp.StatusCode)
	}

	// Go cache put -> 204
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/v1/gocache/"+actionID, strings.NewReader("compiled-go-archive"))
	putReq.Header.Set("X-Go-Output-Id", outputID)
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 on put, got %d", putResp.StatusCode)
	}

	// Go cache hit -> 200 with output ID + bytes
	getResp, err := http.Get(ts.URL + "/v1/gocache/" + actionID)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(getResp.Body)
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK || getResp.Header.Get("X-Go-Output-Id") != outputID || string(body) != "compiled-go-archive" {
		t.Fatalf("unexpected gocache hit: status=%d out=%q body=%q", getResp.StatusCode, getResp.Header.Get("X-Go-Output-Id"), string(body))
	}

	// Python standalone mirror: first miss, second hit.
	for i := range 2 {
		r, err := http.Get(ts.URL + "/v1/mirror/python-build-standalone/20260101/cpython-3.13.tar.gz")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK || string(b) != "fake-python-tarball" {
			t.Fatalf("mirror attempt %d: status=%d body=%q", i, r.StatusCode, string(b))
		}
	}
	if mirrorHits.Load() != 1 {
		t.Fatalf("expected 1 upstream fetch for python mirror, got %d", mirrorHits.Load())
	}

	// Forbidden source check.
	allow.Store(false)
	denied, err := http.Get(ts.URL + "/v1/gocache/" + actionID)
	if err != nil {
		t.Fatal(err)
	}
	_ = denied.Body.Close()
	if denied.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for unknown source, got %d", denied.StatusCode)
	}
}
