package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/klauspost/compress/gzip"

	"github.com/gempir/agenthold/internal/acceptencoding"
)

// minCompress is the size below which compressing saves no packet.
const minCompress = 1 << 10

var gzipWriters = sync.Pool{New: func() any {
	w, _ := gzip.NewWriterLevel(nil, gzip.BestSpeed)
	return w
}}

// polledList reports whether the web app polls r's address and gets the same
// answer most of the time: the agents, one agent and an agent's threads.
// Only name plain JSON here, never a stream, download or preview: the answer
// is held back until it is complete.
func polledList(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/api/v1/agents")
	if !ok || rest == "" {
		return ok
	}
	parts := strings.Split(rest, "/") // "", agent id[, "sessions"]
	return parts[0] == "" && (len(parts) == 2 || (len(parts) == 3 && parts[2] == "sessions"))
}

// revalidateLists answers polls of an unchanged list with 304 and compresses
// changed ones. The handler always runs, so sign-in and access are checked
// first and only a 200 can turn into a 304. The ETag is the hash of the
// answer itself: it can match only if the caller would have received exactly
// what the browser already has.
func revalidateLists(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !polledList(r) {
			next.ServeHTTP(w, r)
			return
		}
		buf := &bufferedResponse{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(buf, r)
		h, body := w.Header(), buf.body.Bytes()
		h.Add("Vary", "Cookie, Authorization, Accept-Encoding")
		if buf.status != http.StatusOK {
			h.Set("Cache-Control", "no-store")
			w.WriteHeader(buf.status)
			_, _ = w.Write(body)
			return
		}
		sum := sha256.Sum256(body)
		// Weak: the same for the compressed and the plain form.
		etag := `W/"` + hex.EncodeToString(sum[:16]) + `"`
		h.Set("ETag", etag)
		h.Set("Cache-Control", "private, no-cache")
		if etagMatches(r.Header.Values("If-None-Match"), etag) {
			h.Del("Content-Type")
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if len(body) >= minCompress && mayCompress(r) {
			var small bytes.Buffer
			zw := gzipWriters.Get().(*gzip.Writer)
			zw.Reset(&small)
			_, err := zw.Write(body)
			if err == nil {
				err = zw.Close()
			}
			gzipWriters.Put(zw)
			if err == nil && small.Len() < len(body) {
				h.Set("Content-Encoding", "gzip")
				body = small.Bytes()
			}
		}
		h.Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	})
}

// mayCompress reports whether the answer to r may be compressed. The size of
// a compressed answer tells something about its content, and thread titles
// come from others (BREACH). Using that takes many requests with the victim's
// cookie, made by a page of the attacker, such as a preview on a sibling
// domain. So requests other sites cause are not compressed. Browsers name the
// source in Sec-Fetch-Site on HTTPS; without HTTPS there is nothing to hide.
func mayCompress(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
		return acceptencoding.Pick(r.Header.Values("Accept-Encoding"), "gzip") != ""
	}
	return false
}

// etagMatches compares weakly: proxies may weaken or strengthen the prefix.
func etagMatches(values []string, etag string) bool {
	etag = strings.TrimPrefix(etag, "W/")
	for part := range strings.SplitSeq(strings.Join(values, ","), ",") {
		if strings.TrimPrefix(strings.TrimSpace(part), "W/") == etag {
			return true
		}
	}
	return false
}

// bufferedResponse holds back status and body; headers go straight through.
type bufferedResponse struct {
	http.ResponseWriter
	status int
	wrote  bool
	body   bytes.Buffer
}

func (b *bufferedResponse) WriteHeader(status int) {
	if !b.wrote {
		b.status, b.wrote = status, true
	}
}

func (b *bufferedResponse) Write(p []byte) (int, error) {
	b.wrote = true
	return b.body.Write(p)
}
