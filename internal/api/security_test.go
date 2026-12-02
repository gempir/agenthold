package api_test

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Downloads keep credentials out of reach of anyone without a terminal. Shared
// users have a terminal, so they read what the owner reads; strangers nothing.
func TestCredentialDownloads(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	tm.share("carol")
	ag := tm.agent.Id
	home := tm.e.home(ag)
	cred := filepath.Join(home, ".fakeagent", "credentials")
	_ = os.MkdirAll(filepath.Dir(cred), 0o755)
	_ = os.WriteFile(cred, []byte("subscription-token"), 0o600)
	_ = os.Symlink(cred, filepath.Join(home, "innocent.txt")) // the agent could plant this

	get := func(c *client, path string) (int, string) {
		r := c.raw("GET", "/agents/"+ag+"/files/content?path="+path, nil)
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	for _, p := range []string{".fakeagent/credentials", "~/.fakeagent/credentials", "innocent.txt", "/etc/agenthold/boot.json"} {
		if code, body := get(tm.bob, p); code != http.StatusNotFound || strings.Contains(body, "subscription-token") {
			t.Fatalf("stranger read %s: %d %q", p, code, body)
		}
	}
	if code, body := get(tm.carol, ".fakeagent/credentials"); code != http.StatusOK || body != "subscription-token" {
		t.Fatalf("shared user: %d %q", code, body)
	}
	_ = os.WriteFile(filepath.Join(home, "notes.txt"), []byte("ok"), 0o644)
	if code, body := get(tm.carol, "notes.txt"); code != http.StatusOK || body != "ok" {
		t.Fatalf("shared user normal file: %d %q", code, body)
	}
}
