package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-chi/chi/v5"
)

func testSite() fstest.MapFS {
	return fstest.MapFS{
		"index.html":    {Data: []byte("<html>app</html>")},
		"assets/app.js": {Data: []byte("console.log(1)")},
	}
}

func get(t *testing.T, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
	return rec
}

func TestCrossOriginPostRejected(t *testing.T) {
	h := New(Config{Web: testSite(), API: func(r chi.Router) {
		r.Post("/api/v1/thing", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	}})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/thing", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestSPA(t *testing.T) {
	h := New(Config{Web: testSite()})
	tests := []struct {
		path     string
		status   int
		contains string
	}{
		{"/", http.StatusOK, "app"},
		{"/index.html", http.StatusOK, "app"},
		{"/agents/123", http.StatusOK, "app"}, // client-side route
		{"/assets/app.js", http.StatusOK, "console.log"},
		{"/assets/missing.js", http.StatusNotFound, ""},
		{"/api/unknown", http.StatusNotFound, "not found"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := get(t, h, tt.path)
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d", rec.Code, tt.status)
			}
			if b := rec.Body.String(); !strings.Contains(b, tt.contains) {
				t.Fatalf("body %q does not contain %q", b, tt.contains)
			}
		})
	}
}

// The web app's policy, word for word: it may frame only its own origin
// (default-src), so previews go through /api/v1/preview/frame.
func TestAppCSP(t *testing.T) {
	h := New(Config{Web: fstest.MapFS{"index.html": {Data: []byte("app")}}})
	rec := get(t, h, "/a/1")
	want := "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data: https:; font-src 'self' data:; connect-src 'self' ws: wss:; " +
		"frame-ancestors 'none'; base-uri 'self'; form-action 'self'"
	if got := rec.Header().Get("Content-Security-Policy"); got != want {
		t.Fatalf("policy %q, want %q", got, want)
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("X-Frame-Options %q", got)
	}
}
