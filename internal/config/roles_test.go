package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// loadYAML loads a config file and validates it, as the server does.
func loadYAML(t *testing.T, body string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTHOLD_CONFIG", path)
	cfg, err := Load()
	if err != nil {
		return nil, err
	}
	return cfg, cfg.Validate()
}

func TestRoleConfigErrors(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, want string }{
		"invalid expression": {`
auth:
  providers:
    - {id: kc, type: oidc, issuer: https://id.example.com, client_id: x, role_attribute_path: "contains(roles[*], 'admin' && "}
`, "role_attribute_path"},
		"strict without path": {`
auth:
  providers:
    - {id: kc, type: oidc, issuer: https://id.example.com, client_id: x, role_attribute_strict: true}
`, "needs role_attribute_path"},
		"github login instead of id": {`
auth:
  providers:
    - {id: gh, type: github, client_id: x, github_roles: {admin: [gempir]}}
`, "numeric GitHub user id"},
		"id in two roles": {`
auth:
  providers:
    - {id: gh, type: github, client_id: x, github_roles: {admin: [1], disabled: [1]}}
`, "listed under both"},
		"invalid default role": {`
auth:
  default_role: "a viewer!"
`, "invalid role name"},
		"invalid github role": {`
auth:
  providers:
    - {id: gh, type: github, client_id: x, github_roles: {"an editor": [1]}}
`, "invalid role name"},
		"negative quota": {`
auth:
  user_max_agents: -1
`, "user_max_agents"},
		"path on github": {`
auth:
  providers:
    - {id: gh, type: github, client_id: x, role_attribute_path: "'Admin'"}
`, "are for oidc providers"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadYAML(t, "public_url: https://a.example.com\n"+tc.yaml)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}
