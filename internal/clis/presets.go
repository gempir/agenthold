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
			ID:              "gh",
			Name:            "GitHub CLI (gh)",
			Description:     "Installs the official GitHub CLI (gh) and injects users' GitHub tokens via the egress proxy.",
			Category:        "Developer Tools",
			Slug:            "gh",
			ToolName:        "GitHub CLI (gh)",
			ToolDescription: "Work with GitHub repositories, pull requests, issues, releases, and Actions from the terminal.",
			Config: ToolConfig{
				Install: InstallConfig{
					Script: `arch=$(dpkg --print-architecture)
version=$(curl -fsSI -o /dev/null -w '%{redirect_url}' https://github.com/cli/cli/releases/latest | sed 's#.*/tag/v##')
dest=$([ "$(id -u)" -eq 0 ] && echo /usr/local/bin || echo "$HOME/.local/bin")
mkdir -p "$dest"
curl -fsSL "https://github.com/cli/cli/releases/download/v${version}/gh_${version}_linux_${arch}.tar.gz" | tar -xz --strip-components=2 -C "$dest" "gh_${version}_linux_${arch}/bin/gh"
chmod +x "$dest/gh"`,
				},
				Instructions: "`gh` is installed and authenticated for GitHub. Use `gh pr`, `gh issue`, `gh repo`, and `gh run`. Run `gh auth status` to check the sign-in.",
				Env: map[string]string{
					"GH_PROMPT_DISABLED":              "1",
					"GH_NO_UPDATE_NOTIFIER":           "1",
					"GH_NO_EXTENSION_UPDATE_NOTIFIER": "1",
				},
				Auth: AuthConfig{
					Mode:             AuthModeCLILogin,
					Label:            "Sign in with browser",
					AllowOrgFallback: true,
					HelpText:         "Runs `gh auth login` for GitHub.com over HTTPS. Copy the one-time code shown below, open github.com/login/device, and paste the code to authorize GitHub CLI.",
					HelpURL:          "https://github.com/login/device",
					CLILogin: &CLILoginConfig{
						Command:         "gh auth login --hostname github.com --git-protocol https --web --insecure-storage",
						CredentialPaths: []string{".config/gh/hosts.yml"},
						URLPattern:      `https://github\.com/login/device\S*`,
						CallbackMode:    CLILoginCallbackPoll,
					},
					Alternatives: []AuthConfig{
						{
							Mode:     AuthModeToken,
							Label:    "Personal access token",
							HelpText: "Create a token (the link pre-fills the name \"agenthold\" and the repo, read:org, workflow, and gist scopes) and paste it below. The token stays in the egress proxy and never enters sandboxes.",
							HelpURL:  "https://github.com/settings/tokens/new?description=agenthold&scopes=repo,read:org,workflow,gist",
							Env: map[string]string{
								"GH_TOKEN": "{{placeholder}}",
							},
							Fields: []FieldSpec{
								{Name: "token", Label: "Personal Access Token", Placeholder: "ghp_... or github_pat_...", Secret: true, Required: true},
							},
							Egress: &EgressAuthConfig{
								Hosts:           []string{"api.github.com", "uploads.github.com"},
								Header:          "Authorization",
								PlaceholderOnly: true,
							},
							Verify: &VerifyConfig{
								URL:           "https://api.github.com/user",
								Method:        "GET",
								LabelJSONPath: "login",
							},
						},
						{
							Mode:     AuthModeFile,
							Label:    "Credentials file",
							HelpText: "Paste ~/.config/gh/hosts.yml from a machine where you are signed in to gh. It only holds the token if you signed in with `gh auth login --insecure-storage` (otherwise the token lives in your OS keychain).",
							File: &FileAuthConfig{
								Paths: []string{".config/gh/hosts.yml"},
							},
						},
					},
				},
			},
		},
		{
			ID:              "twg",
			Name:            "Atlassian CLI (twg) — Jira & Bitbucket Cloud",
			Description:     "Installs the Atlassian Teamwork Graph CLI (twg) for Jira, Bitbucket Cloud, Confluence, and Atlassian Cloud with interactive browser sign-in.",
			Category:        "Developer Tools",
			Slug:            "twg",
			ToolName:        "Atlassian CLI (twg)",
			ToolDescription: "Work with Jira issues, sprints, boards, Bitbucket Cloud repos, PRs, pipelines, and Confluence from the terminal.",
			Config: ToolConfig{
				Install: InstallConfig{
					Script: `dest=$([ "$(id -u)" -eq 0 ] && echo /usr/local/bin || echo "$HOME/.local/bin")
mkdir -p "$dest"
curl -fsSL --retry 2 https://teamwork-graph.atlassian.com/cli/install | bash -s -- --install-dir "$dest" --skip-login --skip-skills --yes`,
				},
				Instructions: "`twg` (Atlassian Teamwork Graph CLI) is installed for Jira and Bitbucket Cloud. Use `twg jira ...` for work items, sprints, and boards, and `twg bb ...` for Bitbucket Cloud repos, pull requests, and pipelines. Prefer `-o json` for structured output and run `twg help <terms>` or `twg help describe <command>` to inspect flags. Run `twg doctor` to check auth status.",
				Env: map[string]string{
					"TWG_AGENT_DEFAULTS":          "1",
					"TWG_SECRET_STORE":            "file",
					"TWG_BACKGROUND_UPDATE_CHECK": "0",
				},
				Auth: AuthConfig{
					Mode:      AuthModeCLILogin,
					InSandbox: true,
					HelpText:  "Click Start sign-in to run `twg setup` for Atlassian OAuth (Jira & Cloud) and optional Bitbucket Cloud token setup. Open the sign-in link in your browser and answer prompts below (send `n` to skip launching a local browser).",
					HelpURL:   "https://developer.atlassian.com/cloud/twg-cli/",
					CLILogin: &CLILoginConfig{
						Command:         "twg setup --force-auth",
						CredentialPaths: []string{".config/twg/auth.conf", ".config/twg/consent.json"},
						Env: map[string]string{
							"TWG_SECRET_STORE":            "file",
							"TWG_PLAIN_TUI":               "1",
							"TWG_BACKGROUND_UPDATE_CHECK": "0",
						},
						URLPattern:   `https://auth\.atlassian\.com/\S+`,
						CallbackMode: CLILoginCallbackAuto,
					},
				},
			},
		},
		{
			ID:              "twg",
			Name:            "Atlassian CLI (twg) — Jira & Bitbucket Cloud",
			Description:     "Installs the Atlassian Teamwork Graph CLI (twg) for Jira, Bitbucket Cloud, Confluence, and Atlassian Cloud with interactive browser sign-in.",
			Category:        "Developer Tools",
			Slug:            "twg",
			ToolName:        "Atlassian CLI (twg)",
			ToolDescription: "Work with Jira issues, sprints, boards, Bitbucket Cloud repos, PRs, pipelines, and Confluence from the terminal.",
			Config: ToolConfig{
				Install: InstallConfig{
					Script: `dest=$([ "$(id -u)" -eq 0 ] && echo /usr/local/bin || echo "$HOME/.local/bin")
mkdir -p "$dest"
curl -fsSL --retry 2 https://teamwork-graph.atlassian.com/cli/install | bash -s -- --install-dir "$dest" --skip-login --skip-skills --yes`,
				},
				Instructions: "`twg` (Atlassian Teamwork Graph CLI) is installed for Jira and Bitbucket Cloud. Use `twg jira ...` for work items, sprints, and boards, and `twg bb ...` for Bitbucket Cloud repos, pull requests, and pipelines. Prefer `-o json` for structured output and run `twg help <terms>` or `twg help describe <command>` to inspect flags. Run `twg doctor` to check auth status.",
				Env: map[string]string{
					"TWG_AGENT_DEFAULTS":          "1",
					"TWG_SECRET_STORE":            "file",
					"TWG_BACKGROUND_UPDATE_CHECK": "0",
				},
				Auth: AuthConfig{
					Mode:      AuthModeCLILogin,
					InSandbox: true,
					HelpText:  "Click Start sign-in to run `twg setup` for Atlassian OAuth (Jira & Cloud) and optional Bitbucket Cloud token setup. Open the sign-in link in your browser and answer prompts below (send `n` to skip launching a local browser).",
					HelpURL:   "https://developer.atlassian.com/cloud/twg-cli/",
					CLILogin: &CLILoginConfig{
						Command:         "twg setup --force-auth",
						CredentialPaths: []string{".config/twg/auth.conf", ".config/twg/consent.json"},
						Env: map[string]string{
							"TWG_SECRET_STORE":            "file",
							"TWG_PLAIN_TUI":               "1",
							"TWG_BACKGROUND_UPDATE_CHECK": "0",
						},
						URLPattern:   `https://auth\.atlassian\.com/\S+`,
						CallbackMode: CLILoginCallbackAuto,
					},
				},
			},
		},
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
		{
			ID:              "mcp-http-token",
			Name:            "Remote MCP Server (HTTP) — Token / API Key",
			Description:     "Connects a Streamable HTTP MCP server with proxy-injected bearer token so credentials never enter sandboxes.",
			Category:        "MCP",
			Slug:            "my-mcp",
			ToolName:        "My MCP Server",
			ToolDescription: "Remote HTTP MCP server authenticated via proxy-protected API token.",
			Config: ToolConfig{
				MCP: &MCPConfig{
					Transport: MCPTransportHTTP,
					URL:       "https://mcp.example.com/mcp",
					Headers: map[string]string{
						"Authorization": "Bearer {{placeholder}}",
					},
				},
				Auth: AuthConfig{
					Mode:             AuthModeToken,
					AllowOrgFallback: false,
					HelpText:         "Paste your API token below. It stays in the egress proxy and never enters sandboxes.",
					Fields: []FieldSpec{
						{Name: "token", Label: "API Token", Secret: true, Required: true},
					},
					Egress: &EgressAuthConfig{
						Hosts:           []string{"mcp.example.com"},
						Header:          "Authorization",
						PlaceholderOnly: true,
					},
				},
			},
		},
		{
			ID:              "mcp-http-oauth2",
			Name:            "Remote MCP Server (HTTP) — OAuth2 / OIDC",
			Description:     "Connects a Streamable HTTP MCP server using OAuth2 browser sign-in with automatic token refresh in the egress proxy.",
			Category:        "MCP",
			Slug:            "oauth-mcp",
			ToolName:        "OAuth MCP Server",
			ToolDescription: "Remote HTTP MCP server authenticated via OAuth2/OIDC.",
			Config: ToolConfig{
				MCP: &MCPConfig{
					Transport: MCPTransportHTTP,
					URL:       "https://mcp.example.com/mcp",
					Headers: map[string]string{
						"Authorization": "Bearer {{placeholder}}",
					},
				},
				Auth: AuthConfig{
					Mode:     AuthModeOAuth2,
					HelpText: "Click Connect to sign in with your account. Tokens refresh automatically in the egress proxy.",
					OAuth: &OAuth2Config{
						Flow:          OAuthFlowAuthCode,
						Issuer:        "https://auth.example.com",
						ClientID:      "your-client-id",
						Scopes:        []string{"openid", "profile", "email", "offline_access"},
						LabelJSONPath: "email",
					},
					Egress: &EgressAuthConfig{
						Hosts:           []string{"mcp.example.com"},
						Header:          "Authorization",
						PlaceholderOnly: true,
					},
				},
			},
		},
		{
			ID:              "mcp-stdio",
			Name:            "Local MCP Server (stdio) — Token / No Auth",
			Description:     "Runs a local stdio MCP server inside each sandbox (via npx, uvx, or an installed binary) with optional proxy-injected API token.",
			Category:        "MCP",
			Slug:            "local-mcp",
			ToolName:        "Local MCP Server",
			ToolDescription: "Local stdio MCP server launched automatically for agent sessions.",
			Config: ToolConfig{
				MCP: &MCPConfig{
					Transport: MCPTransportStdio,
					Command:   "npx",
					Args:      []string{"-y", "@modelcontextprotocol/server-everything"},
					Env: map[string]string{
						"API_TOKEN": "{{placeholder}}",
					},
				},
				Auth: AuthConfig{
					Mode:     AuthModeToken,
					HelpText: "Paste your API token below. The egress proxy swaps the placeholder on requests to api.example.com.",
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
	}
}

// ToolSchemaHelp returns concise JSON schema & examples for the `agenthold tools schema` CLI command.
func ToolSchemaHelp() string {
	return `{
  "slug": "lowercase-slug (1-40 chars, unique per scope, cannot be 'agenthold')",
  "name": "Display Name (1-80 chars)",
  "description": "Short description shown in Settings -> Tools (optional, max 500 chars)",
  "enabled": true,
  "allowedRoles": ["admin", "user"],
  "config": {
    "install": {
      "aptPackages": ["only allowed for org tools (--org), installed as root into shared layer"],
      "script": "bash script; for personal tools install into ~/.local/bin (no sudo); for org tools installs into /usr/local/bin"
    },
    "instructions": "Short usage hint appended to AGENTS.md (optional, max 2000 chars)",
    "env": {
      "MY_TOKEN": "{{placeholder}}"
    },
    "files": {
      ".config/my-cli/config.yaml": "relative to $HOME; supports {{placeholder}}, {{user.email}}, {{user.name}}, {{field.<name>}}"
    },
    "mcp": {
      "transport": "http | stdio (optional; omit for CLI-only tools)",
      "url": "https://mcp.example.com/mcp (http transport)",
      "headers": { "Authorization": "Bearer {{placeholder}}" },
      "command": "npx (stdio transport)",
      "args": ["-y", "my-mcp-server"],
      "env": { "API_TOKEN": "{{placeholder}}" }
    },
    "auth": {
      "mode": "none | token | oauth2 | cli_login",
      "allowOrgFallback": false,
      "inSandbox": false,
      "helpText": "Instructions shown to users in Settings -> Tools",
      "helpUrl": "https://example.com/settings/tokens",
      "fields": [
        { "name": "token", "label": "API Token", "placeholder": "tok_...", "secret": true, "required": true }
      ],
      "egress": {
        "hosts": ["api.example.com"],
        "header": "Authorization",
        "template": "optional Go template e.g. 'Bearer {{.token}}' or 'Basic {{base64 (printf \"%s:%s\" .email .token)}}'",
        "placeholderOnly": true,
        "placeholderPrefix": "optional prefix e.g. glpat-",
        "pathPrefixes": ["/api/"]
      },
      "verify": {
        "url": "https://api.example.com/me",
        "method": "GET",
        "labelJsonPath": "email"
      },
      "oauth": {
        "flow": "authorization_code | device",
        "issuer": "https://auth.example.com",
        "authorizeUrl": "optional if issuer supports OIDC discovery",
        "tokenUrl": "optional if issuer supports OIDC discovery",
        "deviceAuthUrl": "for device flow",
        "userinfoUrl": "optional",
        "clientId": "oauth-client-id",
        "scopes": ["openid", "profile", "email", "offline_access"],
        "labelJsonPath": "email"
      },
      "cliLogin": {
        "command": "my-cli login",
        "credentialPaths": [".config/my-cli/credentials.json"],
        "callbackMode": "auto | stdin | localhost_replay | poll",
        "env": {}
      }
    }
  }
}

Notes:
- Secrets (tokens, OAuth client secrets) are never configured via the agent CLI; users connect their credentials in Settings -> Tools.
- Auth-required MCP servers are automatically attached to sessions once the user connects their credential.
- Personal tools only affect your owner's agents. Admins can promote any personal tool to org-wide in Settings -> Admin -> Tools.`
}
