package clis

// Preset is a starter CLI tool definition admins can pick and customize.
// Presets are pure data using the exact same ToolConfig schema as custom CLIs.
type Preset struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Description     string     `json:"description"`
	Category        string     `json:"category"`
	Slug            string     `json:"slug"`
	ToolName        string     `json:"toolName"`
	ToolDescription string     `json:"toolDescription"`
	Config          ToolConfig `json:"config"`
}

// Presets returns the built-in starter CLI templates.
func Presets() []Preset {
	return []Preset{
		{
			ID:              "gcx",
			Name:            "Grafana CLI (gcx) — Service Account Token",
			Description:     "Pre-configures gcx with your Grafana server and injects users' service account tokens through the egress proxy.",
			Category:        "Observability",
			Slug:            "gcx",
			ToolName:        "Grafana CLI (gcx)",
			ToolDescription: "Query Grafana dashboards, alerts, logs, and manage resources as code.",
			Config: ToolConfig{
				Install: InstallConfig{
					Script: `arch=$(dpkg --print-architecture)
version="v1.3.0"
curl -fsSL "https://github.com/grafana/gcx/releases/download/${version}/gcx_linux_${arch}.tar.gz" | tar -xz -C /usr/local/bin gcx
chmod +x /usr/local/bin/gcx`,
				},
				Instructions: "`gcx` is installed and pre-configured for the `default` Grafana context. Run `gcx config check` or `gcx --help` to inspect commands.",
				Env: map[string]string{
					"GCX_KEYCHAIN":  "off",
					"GRAFANA_TOKEN": "{{placeholder}}",
				},
				Files: map[string]string{
					".config/gcx/config.yaml": `credentials:
  keychain: off
stacks:
  default:
    grafana:
      server: https://myorg.grafana.net
contexts:
  default:
    stack: default
current-context: default
`,
				},
				Auth: AuthConfig{
					Mode:             AuthModeToken,
					AllowOrgFallback: true,
					HelpText:         "Create a Grafana Service Account token in your Grafana instance and paste it below. The token stays in the egress proxy and never enters sandboxes.",
					HelpURL:          "https://myorg.grafana.net/org/serviceaccounts",
					Fields: []FieldSpec{
						{Name: "token", Label: "Service Account Token", Placeholder: "glsa_...", Secret: true, Required: true},
					},
					Egress: &EgressAuthConfig{
						Hosts:           []string{"myorg.grafana.net"},
						Header:          "Authorization",
						PlaceholderOnly: true,
					},
					Verify: &VerifyConfig{
						URL:           "https://myorg.grafana.net/api/user",
						Method:        "GET",
						LabelJSONPath: "email",
					},
				},
			},
		},
		{
			ID:              "gcx-cloud",
			Name:            "Grafana CLI (gcx) — Interactive Browser Login",
			Description:     "Signs users into Grafana Cloud with `gcx login` in a throwaway sandbox and syncs the saved config.",
			Category:        "Observability",
			Slug:            "gcx",
			ToolName:        "Grafana CLI (gcx)",
			ToolDescription: "Query Grafana Cloud dashboards, alerts, and telemetry using your Grafana Cloud account.",
			Config: ToolConfig{
				Install: InstallConfig{
					Script: `arch=$(dpkg --print-architecture)
version="v1.3.0"
curl -fsSL "https://github.com/grafana/gcx/releases/download/${version}/gcx_linux_${arch}.tar.gz" | tar -xz -C /usr/local/bin gcx
chmod +x /usr/local/bin/gcx`,
				},
				Instructions: "`gcx` is installed and authenticated with your Grafana Cloud account. Run `gcx config check` or `gcx --help` to explore.",
				Env: map[string]string{
					"GCX_KEYCHAIN": "off",
				},
				Auth: AuthConfig{
					Mode:      AuthModeCLILogin,
					InSandbox: true,
					HelpText:  "Click Sign in to run `gcx login` in a clean session. After signing in with your browser, paste the callback URL (or code) to finish.",
					CLILogin: &CLILoginConfig{
						Command:         "gcx login",
						CredentialPaths: []string{".config/gcx/config.yaml"},
						Env:             map[string]string{"GCX_KEYCHAIN": "off"},
						CallbackMode:    CLILoginCallbackAuto,
					},
				},
			},
		},
		{
			ID:              "sentry-cli",
			Name:            "Sentry CLI (sentry-cli)",
			Description:     "Installs sentry-cli and injects users' Sentry auth tokens through the egress proxy.",
			Category:        "Observability",
			Slug:            "sentry-cli",
			ToolName:        "Sentry CLI",
			ToolDescription: "Inspect Sentry issues, releases, and source maps.",
			Config: ToolConfig{
				Install: InstallConfig{
					Script: `curl -sL https://sentry.io/get-cli/ | sh`,
				},
				Instructions: "`sentry-cli` is installed and authenticated for Sentry. Run `sentry-cli info` to check the active org and project.",
				Env: map[string]string{
					"SENTRY_AUTH_TOKEN": "{{placeholder}}",
				},
				Auth: AuthConfig{
					Mode:             AuthModeToken,
					AllowOrgFallback: true,
					HelpText:         "Create a Sentry User Auth Token and paste it below.",
					HelpURL:          "https://sentry.io/settings/account/api/auth-tokens/",
					Fields: []FieldSpec{
						{Name: "token", Label: "Sentry Auth Token", Placeholder: "sntrys_...", Secret: true, Required: true},
					},
					Egress: &EgressAuthConfig{
						Hosts:           []string{"sentry.io", "*.ingest.sentry.io"},
						Header:          "Authorization",
						PlaceholderOnly: true,
					},
					Verify: &VerifyConfig{
						URL:           "https://sentry.io/api/0/",
						Method:        "GET",
						LabelJSONPath: "user.email",
					},
				},
			},
		},
		{
			ID:              "glab",
			Name:            "GitLab CLI (glab)",
			Description:     "Installs glab and injects users' GitLab tokens via the egress proxy.",
			Category:        "Developer Tools",
			Slug:            "glab",
			ToolName:        "GitLab CLI (glab)",
			ToolDescription: "Work with GitLab merge requests, issues, and CI pipelines from the terminal.",
			Config: ToolConfig{
				Install: InstallConfig{
					AptPackages: []string{"glab"},
				},
				Instructions: "`glab` is installed and authenticated for GitLab. Use `glab mr`, `glab issue`, and `glab ci`.",
				Env: map[string]string{
					"GITLAB_TOKEN": "{{placeholder}}",
				},
				Auth: AuthConfig{
					Mode:     AuthModeToken,
					HelpText: "Create a GitLab Personal Access Token with api scope.",
					HelpURL:  "https://gitlab.com/-/user_settings/personal_access_tokens",
					Fields: []FieldSpec{
						{Name: "token", Label: "Personal Access Token", Placeholder: "glpat-...", Secret: true, Required: true},
					},
					Egress: &EgressAuthConfig{
						Hosts:           []string{"gitlab.com"},
						PlaceholderOnly: true,
					},
					Verify: &VerifyConfig{
						URL:           "https://gitlab.com/api/v4/user",
						Method:        "GET",
						LabelJSONPath: "username",
					},
				},
			},
		},
		{
			ID:              "custom-token",
			Name:            "Custom CLI — Token / API Key (Proxy-Protected)",
			Description:     "Plug-and-play template for any internal or third-party CLI authenticated with a bearer token or API key.",
			Category:        "Custom",
			Slug:            "my-cli",
			ToolName:        "My CLI",
			ToolDescription: "Company or third-party CLI authenticated via proxy-injected token.",
			Config: ToolConfig{
				Instructions: "`my-cli` is installed and pre-configured. Run `my-cli --help` to see available commands.",
				Env: map[string]string{
					"MY_CLI_TOKEN": "{{placeholder}}",
				},
				Auth: AuthConfig{
					Mode:             AuthModeToken,
					AllowOrgFallback: false,
					HelpText:         "Paste your API token below. It stays in the egress proxy and never enters sandboxes.",
					Fields: []FieldSpec{
						{Name: "token", Label: "API Token", Secret: true, Required: true},
					},
					Egress: &EgressAuthConfig{
						Hosts:           []string{"api.example.com"},
						Header:          "Authorization",
						PlaceholderOnly: true,
					},
				},
			},
		},
		{
			ID:              "custom-oauth2",
			Name:            "Custom CLI — OAuth2 / OIDC Browser Sign-in",
			Description:     "Standard OAuth2/OIDC (Authorization Code + PKCE or Device Flow) with centralized token refresh and proxy injection.",
			Category:        "Custom",
			Slug:            "work-cli",
			ToolName:        "Work CLI",
			ToolDescription: "CLI authenticated with OAuth2/OIDC browser login.",
			Config: ToolConfig{
				Instructions: "`work-cli` is installed and authenticated with your OAuth2 session.",
				Env: map[string]string{
					"WORK_CLI_TOKEN": "{{placeholder}}",
				},
				Auth: AuthConfig{
					Mode:     AuthModeOAuth2,
					HelpText: "Click Connect to sign in with your account. Tokens are refreshed centrally and stay in the egress proxy.",
					OAuth: &OAuth2Config{
						Flow:          OAuthFlowAuthCode,
						Issuer:        "https://auth.example.com",
						ClientID:      "your-client-id",
						Scopes:        []string{"openid", "profile", "email", "offline_access"},
						LabelJSONPath: "email",
					},
					Egress: &EgressAuthConfig{
						Hosts:           []string{"api.example.com"},
						Header:          "Authorization",
						PlaceholderOnly: true,
					},
				},
			},
		},
		{
			ID:              "custom-cli-login",
			Name:            "Custom CLI — Interactive CLI Login",
			Description:     "Runs the CLI's own login command in a throwaway sandbox and syncs the saved credential files to all of the user's agents.",
			Category:        "Custom",
			Slug:            "internal-cli",
			ToolName:        "Internal CLI",
			ToolDescription: "CLI authenticated by running its own interactive login flow.",
			Config: ToolConfig{
				Instructions: "`internal-cli` is installed and signed in. Run `internal-cli --help` to see commands.",
				Auth: AuthConfig{
					Mode:      AuthModeCLILogin,
					InSandbox: true,
					HelpText:  "Click Sign in to run the CLI's browser login in an isolated session, then complete the browser step.",
					CLILogin: &CLILoginConfig{
						Command:         "internal-cli login",
						CredentialPaths: []string{".config/internal-cli/credentials.json"},
						CallbackMode:    CLILoginCallbackAuto,
					},
				},
			},
		},
	}
}
