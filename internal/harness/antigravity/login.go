package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gempir/agenthold/internal/harness"
)

// Account logins for Antigravity.
//
// API keys reach agy as placeholders (GEMINI_API_KEY, GOOGLE_API_KEY); the
// egress proxy puts the real key into the x-goog-api-key header on requests
// to the Gemini and Vertex AI APIs, the only header agy sends it in.
//
// A Google account (the user's Google AI subscription) is signed in with
// agy's own login, as Google allows for clients that run agy over ACP: the
// server runs `agy acp --login` (ACP terminal auth) in a sandbox with a
// throwaway home, the user opens Google's page and pastes the code back, and
// the server keeps the token file agy wrote. The file is agy's (with a
// refresh token, format not documented), so it is kept and delivered as it
// is: each sandbox gets a copy and agy refreshes the access token itself.
// Google does not rotate refresh tokens, so the copies do not log each other
// out. The real credential is inside those sandboxes (Delivery.InSandbox).

// GeminiAPIHost is where agy sends Gemini API requests.
const GeminiAPIHost = "generativelanguage.googleapis.com"

// KindAPIKey is the login kind of a Gemini API key.
const KindAPIKey = "api-key"

// KindGoogle is a Google account signed in with `agy acp --login`.
const KindGoogle = "google"

// TokenFile is where agy keeps a Google sign-in when there is no keyring
// (AGY_ACP_FORCE_FILE_STORAGE, see the adapter's Env), relative to home.
const TokenFile = ".gemini/antigravity-cli/antigravity-oauth-token"

// maxTokenFile bounds a stored token file.
const maxTokenFile = 64 * 1024

// KindAgentPlatformAPIKey is an API key for Gemini Enterprise Agent Platform / Vertex AI.
const KindAgentPlatformAPIKey = "agent-platform-api-key"

// VertexAPIHost is where agy sends Agent Platform / Vertex AI API key requests.
const VertexAPIHost = "aiplatform.googleapis.com"

// LoginKinds implements harness.AccountLoginer.
func (logins) LoginKinds() []harness.LoginKind {
	return []harness.LoginKind{
		{
			ID: KindGoogle, Name: "Google account",
			Description: "Your Google AI plan (or the free tier). Sign in with Google in your browser through Antigravity's own login, then paste the code Google shows. Agents that use it get the sign-in inside their sandbox.",
			SignIn:      true,
		},
		{
			ID: KindAPIKey, Name: "Gemini API key",
			Description: "An API key from Google AI Studio (Gemini Developer API), billed to its project.",
			InputLabel:  "API key (AIza…)",
			APIKey:      true,
		},
		{
			ID: KindAgentPlatformAPIKey, Name: "Agent Platform / Vertex AI API key",
			Description: "A Google Cloud / Vertex AI API key for Gemini Enterprise Agent Platform.",
			InputLabel:  "API key (AIza… or AQ.…)",
			APIKey:      true,
		},
	}
}

// ParseLogin implements harness.AccountLoginer.
func (logins) ParseLogin(_ context.Context, _ *http.Client, kind, input string) (harness.Credential, error) {
	if kind == KindGoogle {
		return parseTokenFile(input)
	}
	v := strings.TrimSpace(input)
	if strings.ContainsAny(v, " \t\r\n") || len(v) > 4096 || v == "" {
		return harness.Credential{}, errors.New("paste only the key, on one line")
	}
	switch kind {
	case KindAPIKey:
		if !strings.HasPrefix(v, "AIza") || len(v) < 30 {
			return harness.Credential{}, errors.New("this is not a Google API key (they start with AIza)")
		}
		return harness.Credential{Kind: kind, Secret: []byte(v), Label: "API key " + harness.Hint(v)}, nil
	case KindAgentPlatformAPIKey:
		if len(v) < 20 {
			return harness.Credential{}, errors.New("this key is too short to be a Google Cloud API key")
		}
		return harness.Credential{Kind: kind, Secret: []byte(v), Label: "Vertex AI key " + harness.Hint(v)}, nil
	default:
		return harness.Credential{}, errors.New("unknown login kind")
	}
}

// parseTokenFile takes the token file `agy acp --login` wrote. Only the
// server's sign-in flow passes one (the kind is not pasted).
func parseTokenFile(input string) (harness.Credential, error) {
	b := []byte(input)
	if len(bytes.TrimSpace(b)) == 0 {
		return harness.Credential{}, errors.New("the Antigravity login stored no Google sign-in")
	}
	if len(b) > maxTokenFile {
		return harness.Credential{}, errors.New("the Google sign-in Antigravity stored is too large")
	}
	if bytes.Contains(b, []byte(harness.PlaceholderMarker)) {
		return harness.Credential{}, errors.New("this is a placeholder, not a Google sign-in")
	}
	label := "Google account"
	if email := findEmail(b); email != "" {
		label += " " + email
	}
	return harness.Credential{Kind: KindGoogle, Secret: b, Label: label}, nil
}

// findEmail returns an "email" field anywhere in a JSON document, if the
// token file is JSON and has one (the label only; the format is agy's).
func findEmail(b []byte) string {
	var v any
	if json.Unmarshal(b, &v) != nil {
		return ""
	}
	var walk func(any, int) string
	walk = func(v any, depth int) string {
		if depth > 4 {
			return ""
		}
		switch t := v.(type) {
		case map[string]any:
			if e, ok := t["email"].(string); ok && strings.Contains(e, "@") && len(e) < 256 {
				return e
			}
			for _, c := range t {
				if e := walk(c, depth+1); e != "" {
					return e
				}
			}
		case []any:
			for _, c := range t {
				if e := walk(c, depth+1); e != "" {
					return e
				}
			}
		}
		return ""
	}
	return walk(v, 0)
}

// Deliver implements harness.AccountLoginer.
func (logins) Deliver(c harness.Credential, seed string) (harness.Delivery, error) {
	switch c.Kind {
	case KindGoogle:
		return harness.Delivery{Files: map[string][]byte{TokenFile: c.Secret}, InSandbox: true}, nil
	case KindAPIKey:
		ph := harness.Placeholder("AIza", seed)
		return harness.Delivery{
			Env:        map[string]string{"GEMINI_API_KEY": ph},
			Injections: []harness.Injection{{Hosts: []string{GeminiAPIHost}, Header: "X-Goog-Api-Key", Placeholder: ph, Value: string(c.Secret)}},
		}, nil
	case KindAgentPlatformAPIKey:
		ph := harness.Placeholder("AIza", seed)
		return harness.Delivery{
			Env: map[string]string{"GOOGLE_API_KEY": ph},
			Injections: []harness.Injection{
				{Hosts: []string{VertexAPIHost, "*.aiplatform.googleapis.com", GeminiAPIHost}, Header: "X-Goog-Api-Key", Placeholder: ph, Value: string(c.Secret)},
			},
		}, nil
	default:
		return harness.Delivery{}, errors.New("unknown login kind")
	}
}

// ManagedFiles implements harness.AccountLoginer: the Google sign-in's token
// file (keys travel in the environment only).
func (logins) ManagedFiles() []string { return []string{TokenFile} }

// logins implements harness.AccountLoginer.
type logins struct{}
