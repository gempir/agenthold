package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

const jsPath = "/assets/index-abcd1234.js"

var jsRaw = bytes.Repeat([]byte("console.log(1);\n"), 200)

func gz(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write(b)
	_ = w.Close()
	return buf.Bytes()
}

func builtSite(t *testing.T) fstest.MapFS {
	t.Helper()
	return fstest.MapFS{
		"index.html":                  {Data: []byte("<html>app</html>")},
		"sw.js":                       {Data: []byte("self.x=1")},
		"manifest.webmanifest":        {Data: []byte(`{"name":"agenthold"}`)},
		"favicon.svg":                 {Data: []byte("<svg/>")},
		"fonts/geist.woff2":           {Data: []byte("wOF2font")},
		"assets/index-abcd1234.js":    {Data: jsRaw},
		"assets/index-abcd1234.js.gz": {Data: gz(t, jsRaw)},
		// The server never looks inside, so any bytes do for brotli.
		"assets/index-abcd1234.js.br": {Data: []byte("brotli-bytes")},
		"assets/plain.js":             {Data: []byte("not hashed")},
	}
}

func request(t *testing.T, h http.Handler, method, target string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, target, nil)
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestWebAppCaching(t *testing.T) {
	h := New(Config{Web: builtSite(t)})
	tests := []struct {
		path, cache, contentType string
		status                   int
	}{
		{"/", "no-cache", "text/html; charset=utf-8", 200},
		{"/a/some-agent", "no-cache", "text/html; charset=utf-8", 200},
		{"/sw.js", "no-cache", "text/javascript; charset=utf-8", 200},
		{"/manifest.webmanifest", "no-cache", "application/manifest+json", 200},
		{"/favicon.svg", "no-cache", "image/svg+xml", 200},
		{"/assets/plain.js", "no-cache", "text/javascript; charset=utf-8", 200},
		{"/fonts/geist.woff2", cacheFonts, "", 200},
		{jsPath, cacheImmutable, "text/javascript; charset=utf-8", 200},
		// A chunk of another release: never remembered, never index.html.
		{"/assets/index-00000000.js", "no-store", "text/plain; charset=utf-8", 404},
		// Compressed variants have no address of their own.
		{jsPath + ".br", "no-store", "text/plain; charset=utf-8", 404},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := get(t, h, tt.path)
			if rec.Code != tt.status || rec.Header().Get("Cache-Control") != tt.cache {
				t.Fatalf("got %d %q, want %d %q", rec.Code, rec.Header().Get("Cache-Control"), tt.status, tt.cache)
			}
			if got := rec.Header().Get("Content-Type"); tt.contentType != "" && got != tt.contentType {
				t.Fatalf("content type = %q", got)
			}
			if strings.Contains(rec.Body.String(), "<html>") && tt.status != 200 {
				t.Fatal("a missing file was answered with index.html")
			}
			if rec.Header().Get("Content-Security-Policy") != appCSP || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatal("security headers missing")
			}
			if tt.status != 200 {
				return
			}
			etag := rec.Header().Get("ETag")
			again := request(t, h, "GET", tt.path, "If-None-Match", etag)
			if etag == "" || again.Code != 304 || again.Body.Len() != 0 || again.Header().Get("Cache-Control") != tt.cache {
				t.Fatalf("revalidation of %s: %d, %d bytes, %v", etag, again.Code, again.Body.Len(), again.Header())
			}
		})
	}
}

func TestWebAppNewReleaseReachesUsers(t *testing.T) {
	old := New(Config{Web: builtSite(t)})
	next := builtSite(t)
	next["index.html"] = &fstest.MapFile{Data: []byte("<html>new</html>")}
	rec := request(t, New(Config{Web: next}), "GET", "/", "If-None-Match", get(t, old, "/").Header().Get("ETag"))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "new") {
		t.Fatalf("got %d %q", rec.Code, rec.Body)
	}
}

func TestWebAppEncodings(t *testing.T) {
	h := New(Config{Web: builtSite(t)})
	etags := map[string]string{}
	for _, tt := range []struct{ accept, want string }{
		{"", ""},
		{"gzip, deflate, br, zstd", "br"},
		{"gzip", "gzip"},
		{"br;q=0, gzip", "gzip"},
		{"br;q=0, gzip;q=0", ""},
		{"identity", ""},
		{"zstd, deflate", ""},
	} {
		t.Run(tt.accept, func(t *testing.T) {
			rec := request(t, h, "GET", jsPath, "Accept-Encoding", tt.accept)
			hd := rec.Header()
			if rec.Code != 200 || hd.Get("Content-Encoding") != tt.want || hd.Get("Vary") != "Accept-Encoding" {
				t.Fatalf("got %d, %v", rec.Code, hd)
			}
			if hd.Get("Content-Length") != strconv.Itoa(rec.Body.Len()) {
				t.Fatalf("length %s, body %d", hd.Get("Content-Length"), rec.Body.Len())
			}
			if tt.want == "gzip" {
				zr, err := gzip.NewReader(rec.Body)
				if err != nil {
					t.Fatal(err)
				}
				if b, _ := io.ReadAll(zr); !bytes.Equal(b, jsRaw) {
					t.Fatal("wrong content")
				}
			}
			etags[tt.want] = hd.Get("ETag")
			// Weakened by a proxy, it still matches.
			if c := request(t, h, "GET", jsPath, "Accept-Encoding", tt.accept, "If-None-Match", "W/"+hd.Get("ETag")); c.Code != 304 || c.Header().Get("Vary") != "Accept-Encoding" {
				t.Fatalf("revalidation: %d %v", c.Code, c.Header())
			}
			head := request(t, h, "HEAD", jsPath, "Accept-Encoding", tt.accept)
			if head.Body.Len() != 0 || head.Header().Get("Content-Length") != hd.Get("Content-Length") || head.Header().Get("ETag") != hd.Get("ETag") {
				t.Fatalf("HEAD: %d bytes, %v", head.Body.Len(), head.Header())
			}
		})
	}
	if etags[""] == etags["br"] || etags["br"] == etags["gzip"] || etags[""] == etags["gzip"] {
		t.Fatalf("encodings share an ETag: %v", etags)
	}
}

// A download that was cut off continues in the same encoding, or starts over.
func TestWebAppRange(t *testing.T) {
	h := New(Config{Web: builtSite(t)})
	full := request(t, h, "GET", jsPath, "Accept-Encoding", "gzip")
	body, etag := full.Body.Bytes(), full.Header().Get("ETag")

	rest := request(t, h, "GET", jsPath, "Accept-Encoding", "gzip", "Range", "bytes=10-", "If-Range", etag)
	if rest.Code != 206 || rest.Header().Get("Content-Encoding") != "gzip" || !bytes.Equal(rest.Body.Bytes(), body[10:]) ||
		rest.Header().Get("Content-Length") != strconv.Itoa(len(body)-10) {
		t.Fatalf("resume: %d %v", rest.Code, rest.Header())
	}
	if r := request(t, h, "GET", jsPath, "Range", "bytes=10-", "If-Range", etag); r.Code != 200 || !bytes.Equal(r.Body.Bytes(), jsRaw) {
		t.Fatalf("resume in another encoding: %d", r.Code)
	}
	if r := request(t, h, "GET", jsPath, "Accept-Encoding", "gzip", "Range", "bytes=0-1,4-5"); r.Code != 206 || r.Header().Get("Content-Encoding") != "" {
		t.Fatalf("two ranges: %d %v", r.Code, r.Header())
	}
	r := request(t, h, "GET", jsPath, "Accept-Encoding", "gzip", "Range", "bytes=999999-")
	if r.Code != 416 || (r.Header().Get("Content-Length") != "" && r.Header().Get("Content-Length") != strconv.Itoa(r.Body.Len())) || r.Header().Get("Content-Encoding") != "" {
		t.Fatalf("bad range: %d %v", r.Code, r.Header())
	}
	if cc := r.Header().Get("Cache-Control"); strings.Contains(cc, "immutable") {
		t.Fatalf("an error is immutable: %q", cc)
	}
}

func TestWebAppNotBuilt(t *testing.T) {
	if rec := get(t, New(Config{Web: fstest.MapFS{".gitkeep": {}}}), "/"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", rec.Code)
	}
}
