package api

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/klauspost/compress/gzip"
)

func TestPolledList(t *testing.T) {
	for path, want := range map[string]bool{
		"/api/v1/agents":                             true,
		"/api/v1/agents/ag_1":                        true,
		"/api/v1/agents/ag_1/sessions":               true,
		"/api/v1/agentsx":                            false,
		"/api/v1/agents/ag_1/terminal":               false,
		"/api/v1/agents/ag_1/files/content":          false,
		"/api/v1/agents/ag_1/services/x/logs/stream": false,
		"/api/v1/agents/ag_1/services/sessions":      false,
		"/api/v1/sessions/s_1/stream":                false,
		"/api/v1/sessions/s_1/history":               false,
		"/api/v1/me":                                 false,
	} {
		if got := polledList(httptest.NewRequestWithContext(t.Context(), "GET", path, nil)); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
	if polledList(httptest.NewRequestWithContext(t.Context(), "POST", "/api/v1/agents", nil)) {
		t.Error("POST")
	}
}

// Anything that is not a list reaches the client while the handler still runs.
func TestRevalidateListsDoesNotHoldBackStreams(t *testing.T) {
	done := make(chan struct{})
	srv := httptest.NewServer(revalidateLists(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "first\n")
		w.(http.Flusher).Flush()
		<-done
	})))
	defer srv.Close()
	defer close(done)
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/api/v1/agents/a/services/web/logs/stream", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if line, err := bufio.NewReader(res.Body).ReadString('\n'); err != nil || line != "first\n" || res.Header.Get("Content-Encoding") != "" || res.Header.Get("ETag") != "" {
		t.Fatalf("%q %v %v", line, err, res.Header)
	}
}

func TestRevalidateListsEncodings(t *testing.T) {
	body := strings.Repeat(`{"title":"thread"},`, 200)
	h := revalidateLists(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
	get := func(headers ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/v1/agents", nil)
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	plain := get()
	if plain.Body.String() != body || plain.Header().Get("Content-Encoding") != "" {
		t.Fatalf("plain: %v", plain.Header())
	}
	z := get("Accept-Encoding", "gzip, br", "Sec-Fetch-Site", "same-origin")
	zr, err := gzip.NewReader(z.Body)
	if err != nil || z.Header().Get("Content-Encoding") != "gzip" || z.Header().Get("ETag") != plain.Header().Get("ETag") {
		t.Fatalf("gzip: %v %v", err, z.Header())
	}
	if b, _ := io.ReadAll(zr); string(b) != body {
		t.Fatal("gzip: wrong content")
	}
	// Requests another site caused, also a preview on a sibling domain.
	for _, site := range []string{"same-site", "cross-site"} {
		if rec := get("Accept-Encoding", "gzip", "Sec-Fetch-Site", site); rec.Header().Get("Content-Encoding") != "" {
			t.Errorf("compressed for %s", site)
		}
	}
	if rec := get("Accept-Encoding", "gzip;q=0"); rec.Header().Get("Content-Encoding") != "" {
		t.Error("compressed for q=0")
	}
	tag := strings.TrimPrefix(plain.Header().Get("ETag"), "W/")
	for _, inm := range []string{"W/" + tag, tag, `"other", W/` + tag} {
		if rec := get("If-None-Match", inm); rec.Code != 304 || rec.Body.Len() != 0 || rec.Header().Get("ETag") == "" {
			t.Errorf("%s: %d", inm, rec.Code)
		}
	}
	if rec := get("If-None-Match", `W/"other"`); rec.Code != 200 {
		t.Errorf("other tag: %d", rec.Code)
	}
}
