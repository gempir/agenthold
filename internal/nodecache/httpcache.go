package nodecache

import (
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// HTTPCache sits in front of upstream HTTP/HTTPS requests inside egress.Proxy
// and serves cacheable package/registry responses from the node's shared Store.
type HTTPCache struct {
	Store *Store
	now   func() time.Time
}

// NewHTTPCache constructs an HTTPCache backed by store.
func NewHTTPCache(store *Store) *HTTPCache {
	return &HTTPCache{Store: store, now: time.Now}
}

// HandlesHost implements egress.HTTPCache.
func (c *HTTPCache) HandlesHost(host string) bool {
	if c == nil || !c.Store.Enabled() {
		return false
	}
	return HandlesHost(host)
}

// ServeHTTP tries to satisfy r from cache or fetch-and-cache via transport.
// Returns handled=false when the request is not eligible for caching so the
// caller falls back to the standard ReverseProxy path.
func (c *HTTPCache) ServeHTTP(w http.ResponseWriter, r *http.Request, scheme, host string, port int, transport http.RoundTripper) (handled bool, status int, cacheResult string) {
	if c == nil || !c.Store.Enabled() {
		return false, 0, ""
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false, 0, ""
	}
	// Never cache authenticated requests or cookies: registry authorization checks
	// (e.g. Docker Hub / GHCR /v2/.../blobs/... -> 307 redirect) always go upstream,
	// while the subsequent unauthenticated signed-CDN blob download is cached.
	if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
		return false, 0, ""
	}
	// Respect explicit client cache bypass.
	if cc := strings.ToLower(r.Header.Get("Cache-Control")); strings.Contains(cc, "no-store") {
		return false, 0, ""
	}

	rule, ok := Match(host, r.URL, r.Header)
	if !ok {
		return false, 0, ""
	}

	now := c.now().UTC()
	hasRange := r.Header.Get("Range") != ""

	// 1. Check local node cache.
	if opened, hit := c.Store.Open(rule.Key); hit {
		if !opened.Meta.Expired(now) {
			defer opened.File.Close()
			c.Store.RecordHit()
			st := serveCachedFile(w, r, opened.Meta, opened.File, "HIT")
			return true, st, "HIT"
		}
		// Stale mutable entry: try conditional revalidation if we have ETag or Last-Modified.
		etag := opened.Meta.Headers["Etag"]
		lastMod := opened.Meta.Headers["Last-Modified"]
		if !hasRange && (etag != "" || lastMod != "") {
			outReq := buildUpstreamRequest(r, scheme, host, port)
			if etag != "" {
				outReq.Header.Set("If-None-Match", etag)
			}
			if lastMod != "" {
				outReq.Header.Set("If-Modified-Since", lastMod)
			}
			res, err := transport.RoundTrip(outReq)
			if err == nil {
				if res.StatusCode == http.StatusNotModified {
					_, _ = io.Copy(io.Discard, res.Body)
					_ = res.Body.Close()
					defer opened.File.Close()
					updatedHdrs := extractCachedHeaders(res.Header)
					c.Store.RefreshTTL(rule.Key, now.Add(rule.TTL), updatedHdrs)
					c.Store.RecordHit()
					st := serveCachedFile(w, r, opened.Meta, opened.File, "REVALIDATED")
					return true, st, "REVALIDATED"
				}
				_ = opened.File.Close()
				c.Store.RecordMiss()
				st := c.streamAndCache(w, r, res, rule, now)
				return true, st, "MISS"
			}
		}
		_ = opened.File.Close()
	}

	// 2. Cache miss: pass Range requests straight through without caching partials.
	if hasRange {
		return false, 0, ""
	}

	c.Store.RecordMiss()
	outReq := buildUpstreamRequest(r, scheme, host, port)
	// Strip client conditional headers on a cache miss so we can store a full 200.
	outReq.Header.Del("If-None-Match")
	outReq.Header.Del("If-Modified-Since")
	res, err := transport.RoundTrip(outReq)
	if err != nil {
		// Let caller handle transport errors uniformly or return 502.
		http.Error(w, "agenthold egress: "+err.Error(), http.StatusBadGateway)
		return true, http.StatusBadGateway, "ERROR"
	}
	st := c.streamAndCache(w, r, res, rule, now)
	return true, st, "MISS"
}

func (c *HTTPCache) streamAndCache(w http.ResponseWriter, r *http.Request, res *http.Response, rule Rule, now time.Time) int {
	defer res.Body.Close()

	// Copy response headers to client.
	copyHeaders(w.Header(), res.Header)
	w.Header().Set("X-Agenthold-Cache", "MISS")

	cacheable := r.Method == http.MethodGet &&
		res.StatusCode == http.StatusOK &&
		!responseForbidsCache(res.Header, rule.Immutable) &&
		(res.ContentLength < 0 || res.ContentLength <= c.Store.BudgetBytes())

	if !cacheable {
		w.WriteHeader(res.StatusCode)
		if r.Method != http.MethodHead {
			_, _ = io.Copy(w, res.Body)
		}
		return res.StatusCode
	}

	tmp, err := c.Store.TempFile("http")
	if err != nil {
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
		return res.StatusCode
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	var hasher hash.Hash
	if rule.VerifySHA256 != "" {
		hasher = sha256.New()
	}

	w.WriteHeader(res.StatusCode)

	var written int64
	budget := c.Store.BudgetBytes()
	overflow := false
	var tmpErr error
	buf := make([]byte, 32*1024)
	for {
		n, rerr := res.Body.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if _, werr := w.Write(chunk); werr != nil {
				_ = tmp.Close()
				return res.StatusCode
			}
			written += int64(n)
			if !overflow && tmpErr == nil {
				if written > budget {
					overflow = true
				} else {
					if _, err := tmp.Write(chunk); err != nil {
						tmpErr = err
					}
					if hasher != nil {
						_, _ = hasher.Write(chunk)
					}
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = tmp.Close()
			return res.StatusCode
		}
	}
	if err := tmp.Close(); err != nil || overflow || tmpErr != nil {
		return res.StatusCode
	}
	// Verify full Content-Length when upstream declared one.
	if res.ContentLength >= 0 && written != res.ContentLength {
		return res.StatusCode
	}
	// Verify content digest for OCI blobs / digest manifests.
	if hasher != nil {
		actual := hex.EncodeToString(hasher.Sum(nil))
		if !strings.EqualFold(actual, rule.VerifySHA256) {
			return res.StatusCode
		}
	}

	meta := EntryMeta{
		Key:        rule.Key,
		Ecosystem:  rule.Ecosystem,
		StatusCode: res.StatusCode,
		Headers:    extractCachedHeaders(res.Header),
		Size:       written,
		Immutable:  rule.Immutable,
		CreatedAt:  now,
		LastUsedAt: now,
	}
	if !rule.Immutable && rule.TTL > 0 {
		meta.ExpiresAt = now.Add(rule.TTL)
	}
	if err := c.Store.Commit(meta, tmpPath); err == nil {
		committed = true
	}
	return res.StatusCode
}

func serveCachedFile(w http.ResponseWriter, r *http.Request, meta EntryMeta, f *os.File, cacheStatus string) int {
	for k, v := range meta.Headers {
		w.Header().Set(k, v)
	}
	w.Header().Set("X-Agenthold-Cache", cacheStatus)

	// Use http.ServeContent when client sent Range (e.g. uv reading wheel zip central directory).
	if r.Header.Get("Range") != "" && meta.Headers["Content-Encoding"] == "" {
		sw := &captureStatusWriter{ResponseWriter: w, status: http.StatusOK}
		http.ServeContent(sw, r, "", meta.CreatedAt, f)
		return sw.status
	}

	w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
	status := meta.StatusCode
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, f)
	}
	return status
}

type captureStatusWriter struct {
	http.ResponseWriter
	status int
}

func (s *captureStatusWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func buildUpstreamRequest(r *http.Request, scheme, host string, port int) *http.Request {
	out := r.Clone(r.Context())
	out.RequestURI = ""
	out.URL.Scheme = scheme
	out.URL.Host = net.JoinHostPort(host, strconv.Itoa(port))
	if (scheme == "https" && port == 443) || (scheme == "http" && port == 80) {
		out.Host = host
	} else {
		out.Host = net.JoinHostPort(host, strconv.Itoa(port))
	}
	// Remove hop-by-hop headers.
	for _, h := range []string{"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Proxy-Connection", "Te", "Trailers", "Transfer-Encoding", "Upgrade"} {
		out.Header.Del(h)
	}
	return out
}

func responseForbidsCache(hdr http.Header, immutable bool) bool {
	if immutable {
		return false
	}
	cc := strings.ToLower(hdr.Get("Cache-Control"))
	return strings.Contains(cc, "no-store") || strings.Contains(cc, "private")
}

var cachedHeaderNames = []string{
	"Content-Type",
	"Content-Encoding",
	"Etag",
	"Last-Modified",
	"Docker-Content-Digest",
	"X-Checksum-Sha256",
}

func extractCachedHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(cachedHeaderNames))
	for _, name := range cachedHeaderNames {
		if v := h.Get(name); v != "" {
			out[name] = v
		}
	}
	return out
}

func copyHeaders(dst, src http.Header) {
	for k, vals := range src {
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}
