package antigravity

import (
	"slices"
	"strings"
	"testing"

	"github.com/gempir/agenthold/internal/harness"
)

func TestAPIKeyLogin(t *testing.T) {
	l := logins{}
	key := "AIza" + strings.Repeat("x", 35)
	c, err := l.ParseLogin(t.Context(), nil, KindAPIKey, "  "+key+"\n")
	if err != nil {
		t.Fatal(err)
	}
	if string(c.Secret) != key || strings.Contains(c.Label, key[:20]) {
		t.Fatalf("credential %+v", c)
	}
	for _, bad := range []string{"sk-ant-api03-xyz", "AIza short", "AIzaSy"} {
		if _, err := l.ParseLogin(t.Context(), nil, KindAPIKey, bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	if _, err := l.ParseLogin(t.Context(), nil, "oauth-personal", key); err == nil {
		t.Fatal("unknown kind accepted")
	}

	d, err := l.Deliver(c, "seed1")
	if err != nil {
		t.Fatal(err)
	}
	ph := d.Env["GEMINI_API_KEY"]
	if !strings.Contains(ph, harness.PlaceholderMarker) || strings.Contains(ph, key) || d.InSandbox || len(d.Files) != 0 {
		t.Fatalf("delivery %+v", d)
	}
	if len(d.Injections) != 1 {
		t.Fatalf("injections %+v", d.Injections)
	}
	in := d.Injections[0]
	if in.Placeholder != ph || in.Value != key || !slices.Equal(in.Hosts, []string{GeminiAPIHost}) || !strings.EqualFold(in.Header, "x-goog-api-key") {
		t.Fatalf("injection %+v", in)
	}
}

func TestAuthorizationURLAndLoginResponse(t *testing.T) {
	raw := "https://accounts.google.com/o/oauth2/auth?response_type=code&state=abc123&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback"
	parsed, ok := ExtractAuthorizationURL(AuthURLPrefix + raw)
	if !ok {
		t.Fatal("expected authorization URL to be extracted")
	}
	if parsed.State != "abc123" || parsed.RedirectURI != CodeRedirectURI {
		t.Fatalf("parsed = %+v", parsed)
	}
	if got, err := ValidateLoginResponse(parsed, "4/0AeanS-code_123"); err != nil || got != "4/0AeanS-code_123" {
		t.Fatalf("raw code: got=%q err=%v", got, err)
	}
	cb := CodeRedirectURI + "?state=abc123&code=xyz"
	if got, err := ValidateLoginResponse(parsed, cb); err != nil || got != cb {
		t.Fatalf("callback URL: got=%q err=%v", got, err)
	}
	if _, err := ValidateLoginResponse(parsed, CodeRedirectURI+"?state=wrong&code=xyz"); err == nil {
		t.Fatal("mismatched state accepted")
	}
}

func TestGoogleAccountLogin(t *testing.T) {
	l := logins{}
	k, ok := harness.FindKind(l, KindGoogle)
	if !ok || !k.SignIn {
		t.Fatalf("google kind %+v", k)
	}
	file := `{"token":{"refresh_token":"1//r"},"account":{"email":"me@example.com"}}`
	c, err := l.ParseLogin(t.Context(), nil, KindGoogle, file)
	if err != nil {
		t.Fatal(err)
	}
	if string(c.Secret) != file || c.Label != "Google account me@example.com" {
		t.Fatalf("credential %+v", c)
	}
	// Not JSON (the format is agy's): kept as it is, with a plain label.
	if c, err := l.ParseLogin(t.Context(), nil, KindGoogle, "opaque\x00bytes"); err != nil || c.Label != "Google account" {
		t.Fatalf("opaque: %+v %v", c, err)
	}
	for _, bad := range []string{"", "  \n", strings.Repeat("x", maxTokenFile+1), harness.Placeholder("", "s")} {
		if _, err := l.ParseLogin(t.Context(), nil, KindGoogle, bad); err == nil {
			t.Fatalf("%.20q accepted", bad)
		}
	}
	d, err := l.Deliver(c, "seed")
	if err != nil {
		t.Fatal(err)
	}
	if !d.InSandbox || string(d.Files[TokenFile]) != file || len(d.Env) != 0 || len(d.Injections) != 0 {
		t.Fatalf("delivery %+v", d)
	}
	if !slices.Contains(l.ManagedFiles(), TokenFile) {
		t.Fatal("token file not managed")
	}
}
