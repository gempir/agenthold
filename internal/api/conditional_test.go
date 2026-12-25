package api_test

import (
	"io"
	"net/http"
	"testing"

	"github.com/gempir/agenthold/internal/api/gen"
)

// poll fetches a list the way a browser revalidates it.
func (c *client) poll(path, etag string) *http.Response {
	c.t.Helper()
	req, _ := http.NewRequestWithContext(c.t.Context(), http.MethodGet, c.base+"/api/v1"+path, nil)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	_ = res.Body.Close()
	return res
}

func TestUnchangedListsAnswerNotModified(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	bob := e.login("bob", "Bob", "b@example.com")
	bobID := bob.me().Id
	ag := e.fakeAgent(alice, "")
	var sess gen.Session
	expect(t, "create", alice.do("POST", "/agents/"+ag.Id+"/sessions", map[string]string{}, &sess), 201)
	threads := "/agents/" + ag.Id + "/sessions"

	first := alice.poll(threads, "")
	etag := first.Header.Get("ETag")
	if first.StatusCode != http.StatusOK || etag == "" || first.Header.Get("Cache-Control") != "private, no-cache" ||
		first.Header.Get("Vary") != "Cookie, Authorization, Accept-Encoding" {
		t.Fatalf("first: %d %v", first.StatusCode, first.Header)
	}
	expect(t, "unchanged", alice.poll(threads, etag).StatusCode, 304)

	expect(t, "rename", alice.do("PATCH", "/sessions/"+sess.Id, map[string]string{"title": "Renamed"}, nil), 200)
	changed := alice.poll(threads, etag)
	expect(t, "changed", changed.StatusCode, 200)
	etag = changed.Header.Get("ETag")

	// Knowing the tag gives nobody access.
	refused := func(what string, c *client, want int) {
		t.Helper()
		res := c.poll(threads, etag)
		if res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("ETag") != "" {
			t.Fatalf("%s: %d %v", what, res.StatusCode, res.Header)
		}
	}
	refused("signed out", e.anon(), 401)
	refused("another user", bob, 404)
	expect(t, "share", alice.do("POST", "/agents/"+ag.Id+"/shares", gen.ShareInput{Email: "b@example.com"}, nil), 200)
	// Bob's list says he is not the owner, so Alice's copy is not his.
	shared := bob.poll(threads, etag)
	expect(t, "shared", shared.StatusCode, 200)
	expect(t, "shared, unchanged", bob.poll(threads, shared.Header.Get("ETag")).StatusCode, 304)
	expect(t, "unshare", alice.do("DELETE", "/agents/"+ag.Id+"/shares/"+bobID, nil, nil), 204)
	etag = shared.Header.Get("ETag")
	refused("access revoked", bob, 404)
}
