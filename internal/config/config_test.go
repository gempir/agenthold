package config

import (
	"net/netip"
	"strings"
	"testing"
)

func TestExpandDefaults(t *testing.T) {
	t.Setenv("SET_VAR", "from-env")
	cfg := &Config{}
	if err := Parse([]byte("listen: ${UNSET_VAR:-:7000}\npublic_url: ${SET_VAR:-nope}\ndev_proxy: $plain$$x$${SET_VAR}\n"), cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":7000" || cfg.PublicURL != "from-env" || cfg.DevProxy != "$plain$$x${SET_VAR}" {
		t.Fatalf("cfg %+v", cfg)
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name, yaml, wantErr string
	}{
		{"unknown field", "listn: x", "field listn not found"},
		{"oidc without issuer", "auth: {providers: [{id: a, type: oidc, client_id: c}]}", "issuer is required"},
		{"bad type", "auth: {providers: [{id: a, type: saml, client_id: c}]}", "unknown type"},
		{"duplicate", "auth: {providers: [{id: a, type: github, client_id: c}, {id: a, type: github, client_id: c}]}", "duplicate id"},
		{"no client id", "auth: {providers: [{id: a, type: github}]}", "client_id is required"},
		{"bad id", "auth: {providers: [{id: a/b, type: github, client_id: c}]}", "path segment"},
		{"reserved id", "auth: {providers: [{id: local, type: github, client_id: c}]}", "reserved"},
		{"default memory below floor", "sandbox: {default_memory_mb: 128}", "at least 1024"},
		{"max memory below floor", "sandbox: {default_memory_mb: 1024, max_memory_mb: 512}", "at least 1024"},
		{"default memory above max", "sandbox: {default_memory_mb: 8192, max_memory_mb: 4096}", "must not exceed max_memory_mb"},
		{"default cpus below one", "sandbox: {default_cpus: 0.5}", "at least 1"},
		{"local without username", "auth: {local: {password_hash: x}}", "auth.local.username"},
		{"local with plaintext password", "auth: {local: {username: admin, password_hash: hunter2}}", "not an argon2id hash"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &Config{}
			err := Parse([]byte(tt.yaml), cfg)
			if err == nil {
				ApplyDefaults(cfg)
				err = cfg.Validate()
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidateHostSuffix(t *testing.T) {
	for _, tc := range []struct {
		suffix, main string
		ok           bool
	}{
		{"", "agents.example.com", true},
		{".apps.example.com", "agents.example.com", true},
		{"-demo.agenthold.dev", "demo.agenthold.dev", true},
		{".localhost", "localhost", true},
		{"apps.example.com", "x", false},              // no leading . or -
		{".Apps.example.com", "x", false},             // uppercase
		{"-example", "x", false},                      // "-" needs a domain
		{".apps..example.com", "x", false},            // empty label
		{".apps.example.com.", "x", false},            // trailing dot
		{".-apps.example.com", "x", false},            // label starts with -
		{".apps_x.example.com", "x", false},           // underscore
		{".example.com", "agents.example.com", false}, // main host would match
		{"-demo.agenthold.dev", "x-demo.agenthold.dev", false},
		{"-" + strings.Repeat("a", 23) + ".example.dev", "x", false}, // label too long for 40-char names
		{"-" + strings.Repeat("a", 22) + ".example.dev", "x", true},
		{".dev", "x", false}, // a public suffix
		{".co.uk", "x", false},
		{"-x.dev", "x", false}, // web-x.dev is its own registrable domain
		{".github.io", "x", false},
		{".demo.agenthold.dev", "demo.agenthold.dev", false}, // below the main host
		{".apps.agents.example.com", "agents.example.com", false},
		{".agents-apps.example.com", "agents.example.com", true},
	} {
		err := ValidateHostSuffix(tc.suffix, tc.main)
		if (err == nil) != tc.ok {
			t.Errorf("ValidateHostSuffix(%q, %q) = %v, want ok=%v", tc.suffix, tc.main, err, tc.ok)
		}
	}
}

func TestEgressAllowPrivate(t *testing.T) {
	cfg := &Config{}
	yml := `
egress:
  allow_private:
    - grafana-internal.moebel.check24-test.de
    - "*.moebel.check24-test.de"
    - "*.internal"
    - grafana
    - 10.20.0.0/16
    - 172.16.1.5
    - 192.168.10.0/24
    - 100.64.0.0/10
    - fd00:1234::/32
    - fd00::5
`
	if err := Parse([]byte(yml), cfg); err != nil {
		t.Fatal(err)
	}
	ApplyDefaults(cfg)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid allow_private rejected: %v", err)
	}
	al, err := ParsePrivateAllowlist(cfg.Egress.AllowPrivate)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host, ip string
		want     bool
	}{
		{"grafana-internal.moebel.check24-test.de", "10.99.0.1", true},
		{"Grafana-Internal.Moebel.Check24-Test.De.", "10.99.0.1", true},
		{"prom.moebel.check24-test.de", "10.99.0.1", true},
		{"a.b.moebel.check24-test.de", "10.99.0.1", true},
		{"moebel.check24-test.de", "10.99.0.1", false},
		{"evil-moebel.check24-test.de", "10.99.0.1", false},
		{"db.internal", "10.99.0.1", true},
		{"grafana", "10.99.0.1", true},
		{"", "10.20.5.6", true},
		{"unlisted.example", "10.20.5.6", true},
		{"", "10.21.5.6", false},
		{"", "172.16.1.5", true},
		{"", "172.16.1.6", false},
		{"", "192.168.10.42", true},
		{"", "100.100.100.100", true},
		{"", "fd00:1234::9", true},
		{"", "fd00::5", true},
		{"", "fd00::6", false},
	} {
		var ip netip.Addr
		if tc.ip != "" {
			ip = netip.MustParseAddr(tc.ip)
		}
		if got := al.Allows(tc.host, ip); got != tc.want {
			t.Errorf("Allows(%q, %q) = %v, want %v", tc.host, tc.ip, got, tc.want)
		}
	}

	invalid := []string{
		"",
		" ",
		"10.0.0.1 ",
		"grafana.internal:3000",
		"https://grafana.internal",
		"*",
		"*.",
		"*.*.example.com",
		"foo*.example.com",
		"localhost",
		"sub.localhost",
		"*.localhost",
		"127.0.0.1",
		"127.0.0.0/8",
		"::1",
		"::1/128",
		"169.254.169.254",
		"169.254.0.0/16",
		"fe80::1",
		"fe80::/10",
		"0.0.0.0/0",
		"::/0",
		"10.0.0.0/7",
		"10.20.0.1/16",
		"10.20.0.0/99",
		"1.1.1.1",
		"8.8.8.0/24",
		"10.20.30.999",
		"10.20.30",
		"::ffff:10.0.0.0/104",
	}
	for _, entry := range invalid {
		c := &Config{}
		ApplyDefaults(c)
		c.Egress.AllowPrivate = []string{entry}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "egress.allow_private[0]") {
			t.Errorf("entry %q: err = %v, want egress.allow_private[0] error", entry, err)
		}
	}
}

func TestSharedCacheConfig(t *testing.T) {
	// Default budget is 20 GiB.
	cfg := &Config{}
	ApplyDefaults(cfg)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default validate: %v", err)
	}
	if !cfg.Sandbox.Cache.Enabled() || cfg.Sandbox.Cache.BudgetBytes() != 20<<30 || cfg.Sandbox.Cache.Port != DefaultCachePort {
		t.Fatalf("unexpected cache defaults: %+v", cfg.Sandbox.Cache)
	}

	// budget_gb: 0 disables the shared cache cleanly.
	cfg = &Config{}
	if err := Parse([]byte("sandbox:\n  cache:\n    budget_gb: 0\n"), cfg); err != nil {
		t.Fatal(err)
	}
	ApplyDefaults(cfg)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("disabled cache validate: %v", err)
	}
	if cfg.Sandbox.Cache.Enabled() || cfg.Sandbox.Cache.BudgetBytes() != 0 {
		t.Fatalf("expected disabled cache, got %+v", cfg.Sandbox.Cache)
	}

	// Negative budget fails validation.
	cfg = &Config{}
	if err := Parse([]byte("sandbox:\n  cache:\n    budget_gb: -5\n"), cfg); err != nil {
		t.Fatal(err)
	}
	ApplyDefaults(cfg)
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "sandbox.cache.budget_gb") {
		t.Fatalf("expected budget_gb validation error, got %v", err)
	}

	// AGENTHOLD_CACHE_BUDGET_GB env override.
	t.Setenv("AGENTHOLD_CACHE_BUDGET_GB", "50")
	cfg = &Config{}
	applyEnv(cfg)
	ApplyDefaults(cfg)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("env override validate: %v", err)
	}
	if cfg.Sandbox.Cache.BudgetBytes() != 50<<30 {
		t.Fatalf("expected 50 GiB from env, got %d", cfg.Sandbox.Cache.BudgetBytes())
	}
}
