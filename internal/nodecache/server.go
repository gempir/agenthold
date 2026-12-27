package nodecache

import (
	"context"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

// SourceChecker verifies that an incoming connection belongs to a sandbox
// running on this node (mirroring egress.Agents without creating an import cycle).
type SourceChecker func(ctx context.Context, ip netip.Addr) bool

// Server serves direct node-local cache endpoints to sandboxes on this node:
//
//   - GET/PUT /v1/gocache/{actionHex}
//     Shared Go build and test cache backend for GOCACHEPROG (`sandboxd gocacheprog`).
//   - GET/HEAD /v1/mirror/python-build-standalone/{path...}
//     Pull-through cache for uv's UV_PYTHON_INSTALL_MIRROR (Python standalone builds).
//   - GET /healthz
//     Health check.
type Server struct {
	Store        *Store
	AllowSource  SourceChecker
	Upstream     http.RoundTripper
	PythonBase   string // override for tests; default https://github.com/astral-sh/python-build-standalone/releases/download
	Logger       *slog.Logger
	now          func() time.Time
	defaultRound http.RoundTripper
}

const defaultPythonStandaloneBase = "https://github.com/astral-sh/python-build-standalone/releases/download"

// Handler returns the HTTP handler for the node-local cache server.
func (s *Server) Handler() http.Handler {
	if s.now == nil {
		s.now = time.Now
	}
	if s.Logger == nil {
		s.Logger = slog.Default()
	}
	if s.defaultRound == nil {
		s.defaultRound = &http.Transport{
			ForceAttemptHTTP2:     true,
			MaxIdleConnsPerHost:   8,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 5 * time.Minute,
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/v1/gocache/", s.handleGoCache)
	mux.HandleFunc("/v1/mirror/python-build-standalone/", s.handlePythonMirror)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" && s.AllowSource != nil {
			ap, err := netip.ParseAddrPort(r.RemoteAddr)
			if err != nil || !s.AllowSource(r.Context(), ap.Addr().Unmap()) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) handleGoCache(w http.ResponseWriter, r *http.Request) {
	if !s.Store.Enabled() {
		http.Error(w, "node cache disabled", http.StatusServiceUnavailable)
		return
	}
	actionHex := strings.TrimPrefix(r.URL.Path, "/v1/gocache/")
	if !validHexID(actionHex) {
		http.Error(w, "invalid action id", http.StatusBadRequest)
		return
	}
	key := "gocache/v1/" + actionHex

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		opened, ok := s.Store.Open(key)
		if !ok {
			s.Store.RecordMiss()
			http.NotFound(w, r)
			return
		}
		defer opened.File.Close()
		s.Store.RecordHit()
		if opened.Meta.OutputID != "" {
			w.Header().Set("X-Go-Output-Id", opened.Meta.OutputID)
		}
		if !opened.Meta.CreatedAt.IsZero() {
			w.Header().Set("X-Go-Time", opened.Meta.CreatedAt.UTC().Format(time.RFC3339Nano))
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(opened.Meta.Size, 10))
		w.Header().Set("X-Agenthold-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = io.Copy(w, opened.File)
		}

	case http.MethodPut:
		outputHex := strings.TrimSpace(r.Header.Get("X-Go-Output-Id"))
		if !validHexID(outputHex) {
			http.Error(w, "invalid X-Go-Output-Id", http.StatusBadRequest)
			return
		}
		meta := EntryMeta{
			Key:       key,
			Ecosystem: EcosystemGo,
			OutputID:  outputHex,
			Immutable: true,
			CreatedAt: s.now().UTC(),
		}
		if err := s.Store.Put(meta, r.Body); err != nil {
			s.Logger.Warn("nodecache gocache put", "action", actionHex, "err", err)
			http.Error(w, "store error", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "GET, HEAD, PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handlePythonMirror proxies and caches immutable python-build-standalone
// release assets for uv (UV_PYTHON_INSTALL_MIRROR).
func (s *Server) handlePythonMirror(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/v1/mirror/python-build-standalone/")
	clean := path.Clean("/" + rel)
	if clean == "/" || strings.Contains(rel, "..") || strings.ContainsAny(rel, "\\\x00") {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	rel = strings.TrimPrefix(clean, "/")
	key := "mirror/python-build-standalone/" + rel

	if s.Store.Enabled() {
		if opened, ok := s.Store.Open(key); ok {
			defer opened.File.Close()
			s.Store.RecordHit()
			serveCachedFile(w, r, opened.Meta, opened.File, "HIT")
			return
		}
		s.Store.RecordMiss()
	}

	base := s.PythonBase
	if base == "" {
		base = defaultPythonStandaloneBase
	}
	target := strings.TrimRight(base, "/") + "/" + rel
	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, target, nil)
	if err != nil {
		http.Error(w, "bad upstream request", http.StatusBadGateway)
		return
	}
	if ua := r.Header.Get("User-Agent"); ua != "" {
		upReq.Header.Set("User-Agent", ua)
	}
	client := &http.Client{Transport: s.transport()}
	res, err := client.Do(upReq)
	if err != nil {
		http.Error(w, "upstream fetch failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer res.Body.Close()

	copyHeaders(w.Header(), res.Header)
	w.Header().Set("X-Agenthold-Cache", "MISS")

	if !s.Store.Enabled() || r.Method != http.MethodGet || res.StatusCode != http.StatusOK ||
		(res.ContentLength >= 0 && res.ContentLength > s.Store.BudgetBytes()) {
		w.WriteHeader(res.StatusCode)
		if r.Method != http.MethodHead {
			_, _ = io.Copy(w, res.Body)
		}
		return
	}

	tmp, err := s.Store.TempFile("pymirror")
	if err != nil {
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
		return
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	w.WriteHeader(res.StatusCode)
	var written int64
	budget := s.Store.BudgetBytes()
	overflow := false
	var tmpErr error
	buf := make([]byte, 32*1024)
	for {
		n, rerr := res.Body.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if _, werr := w.Write(chunk); werr != nil {
				_ = tmp.Close()
				return
			}
			written += int64(n)
			if !overflow && tmpErr == nil {
				if written > budget {
					overflow = true
				} else if _, err := tmp.Write(chunk); err != nil {
					tmpErr = err
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = tmp.Close()
			return
		}
	}
	if err := tmp.Close(); err != nil || overflow || tmpErr != nil {
		return
	}
	if res.ContentLength >= 0 && written != res.ContentLength {
		return
	}
	meta := EntryMeta{
		Key:        key,
		Ecosystem:  EcosystemPython,
		StatusCode: res.StatusCode,
		Headers:    extractCachedHeaders(res.Header),
		Size:       written,
		Immutable:  true,
		CreatedAt:  s.now().UTC(),
	}
	if err := s.Store.Commit(meta, tmpPath); err == nil {
		committed = true
	}
}

func (s *Server) transport() http.RoundTripper {
	if s.Upstream != nil {
		return s.Upstream
	}
	return s.defaultRound
}

func validHexID(s string) bool {
	if len(s) < 16 || len(s) > 128 || len(s)%2 != 0 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
