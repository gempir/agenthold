// Package config loads the server configuration from a YAML file and the environment.
//
// The file path comes from AGENTHOLD_CONFIG. ${VAR} references inside the file
// are expanded from the environment, so secrets can stay out of the file.
// A few common settings can also be overridden directly by environment variables.
package config

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jmespath-community/go-jmespath"
	"go.yaml.in/yaml/v3"
	"golang.org/x/net/publicsuffix"

	"github.com/gempir/agenthold/internal/password"
)

// Config is the complete server configuration.
type Config struct {
	Listen    string `yaml:"listen"`
	PublicURL string `yaml:"public_url"`
	DataDir   string `yaml:"data_dir"`
	// DevProxy is the Vite dev server URL used in development.
	DevProxy string `yaml:"dev_proxy"`
	// TestHarness offers the scripted test harness (development and tests;
	// its binary is not in the production image).
	TestHarness bool    `yaml:"test_harness"`
	Auth        Auth    `yaml:"auth"`
	Sandbox     Sandbox `yaml:"sandbox"`
	Egress      Egress  `yaml:"egress"`
	Secrets     Secrets `yaml:"secrets"`
	// Nodes configures how edge nodes reach this controller.
	Nodes Nodes `yaml:"nodes"`
	// Node configures `agenthold node` (an edge node).
	Node Node `yaml:"node"`
	// Preview configures preview URLs for ports exposed by machines.
	Preview Preview `yaml:"preview"`
	// Git configures account-level git integrations.
	Git Git `yaml:"git"`
	// Retired keys are ignored so existing config files keep loading.
	Executor   yaml.Node `yaml:"executor"`
	Org        yaml.Node `yaml:"org"`
	LegacyApps yaml.Node `yaml:"apps"`
	// LegacyDatabase is the retired database.url: the database is always
	// <data_dir>/agenthold.db. Validate rejects a url pointing elsewhere.
	LegacyDatabase struct {
		URL string `yaml:"url"`
	} `yaml:"database"`
}

// DatabasePath is the SQLite database file.
func (c *Config) DatabasePath() string { return filepath.Join(c.DataDir, "agenthold.db") }

// Git configures account-level git integrations.
type Git struct {
	// GitHub lets users connect their GitHub account in Settings → Git with
	// GitHub's device flow instead of pasting a personal access token.
	GitHub GitHubConnect `yaml:"github"`
}

// GitHubConnect is the OAuth App or GitHub App users connect their GitHub
// account through. Its device flow must be enabled in the app's settings.
type GitHubConnect struct {
	// ClientID of the app. Empty turns "Connect GitHub" off.
	ClientID string `yaml:"client_id"`
	// ClientSecret is optional. With it the server refreshes the expiring
	// user tokens of a GitHub App and revokes a token when its user
	// disconnects. Without it, expiring tokens must be reconnected.
	ClientSecret string `yaml:"client_secret"`
	// Scopes an OAuth App asks for (GitHub Apps ignore them: their
	// permissions are set on the app). Default repo, read:org, workflow, gist.
	Scopes []string `yaml:"scopes"`
	// URL and APIURL override github.com for GitHub Enterprise Server
	// (https://ghe.example.com and https://ghe.example.com/api/v3).
	URL    string `yaml:"url"`
	APIURL string `yaml:"api_url"`
}

// Enabled reports whether users can connect GitHub accounts.
func (g GitHubConnect) Enabled() bool { return g.ClientID != "" }

// Host is the git host connected credentials are stored for.
func (g GitHubConnect) Host() string {
	u, err := url.Parse(g.URL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// Preview configures exposure (preview URLs).
type Preview struct {
	// HostSuffix turns preview URLs on: an exposure named "web" is served at
	// "web" + HostSuffix. It starts with "." (".apps.example.com": one
	// wildcard subdomain level) or "-" ("-demo.example.com": names share the
	// first label, so a one-level wildcard certificate of the parent domain
	// covers them). Empty turns the feature off.
	HostSuffix string `yaml:"host_suffix"`
}

// MaxExposureName is the longest exposure name (one DNS label part).
const MaxExposureName = 40

// ValidateHostSuffix checks preview.host_suffix against the main host.
func ValidateHostSuffix(suffix, mainHost string) error {
	if suffix == "" {
		return nil
	}
	if suffix != strings.ToLower(suffix) {
		return errors.New("must be lowercase")
	}
	if suffix[0] != '.' && suffix[0] != '-' {
		return errors.New(`must start with "." or "-"`)
	}
	rest := suffix[1:]
	if suffix[0] == '-' && !strings.Contains(rest, ".") {
		return errors.New(`a "-" suffix needs a domain after the dash, like "-demo.example.com"`)
	}
	labels := strings.Split(rest, ".")
	for _, l := range labels {
		if !validLabel(l) {
			return fmt.Errorf("%q is not a valid hostname label", l)
		}
	}
	if suffix[0] == '-' && MaxExposureName+1+len(labels[0]) > 63 {
		return fmt.Errorf("the first label %q is too long: names plus it must fit in 63 characters", labels[0])
	}
	if len(rest) > 200 {
		return errors.New("too long")
	}
	// The domain exposure hosts live under must be one you control: with a
	// public suffix ("-x.dev", ".co.uk") there is no wildcard to point at.
	parent := rest
	if suffix[0] == '-' {
		_, parent, _ = strings.Cut(rest, ".")
	}
	// (Unlisted single-label names such as "localhost" are allowed for development.)
	if ps, icann := publicsuffix.PublicSuffix(parent); ps == parent && (icann || strings.Contains(parent, ".")) {
		return fmt.Errorf("exposure hosts would sit directly under the public suffix %q; use a domain you own", parent)
	}
	h := strings.ToLower(mainHost)
	if h != "" && strings.HasSuffix(h, suffix) {
		return fmt.Errorf("the main host %q must not end with it", mainHost)
	}
	// Exposures below the main host ("web.agents.example.com" for main host
	// "agents.example.com") could set cookies with Domain=<main host>, which
	// browsers send to the main host. Keep them beside it instead. (A main
	// host that is itself a public suffix, such as "localhost", cannot be a
	// cookie domain.)
	if ps, _ := publicsuffix.PublicSuffix(h); h != "" && ps != h && suffix[0] == '.' && (rest == h || strings.HasSuffix(rest, "."+h)) {
		return fmt.Errorf("exposure hosts must not be subdomains of the main host %q", mainHost)
	}
	return nil
}

// PreviewSameSite reports whether exposure hosts share a registrable domain
// (a "site") with the main host. Then they are isolated from it only by the
// host-only cookies and checks agenthold makes, not by the browser's
// same-site rules.
func PreviewSameSite(suffix, mainHost string) bool {
	if suffix == "" || mainHost == "" || net.ParseIP(mainHost) != nil {
		return false
	}
	a, err1 := publicsuffix.EffectiveTLDPlusOne(strings.ToLower(mainHost))
	b, err2 := publicsuffix.EffectiveTLDPlusOne("x" + suffix)
	return err1 == nil && err2 == nil && a == b
}

// validLabel checks a DNS label (RFC 1123).
func validLabel(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for _, c := range l {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// Nodes configures the controller's listener for edge nodes.
type Nodes struct {
	// Listen is the TLS listener edge nodes dial. Default ":8091"; "off"
	// disables edge nodes. It is not HTTP and must not sit behind a proxy that
	// terminates TLS: nodes pin the controller's own certificate.
	Listen string `yaml:"listen"`
	// Advertise is the host:port written into join tokens. Default: the
	// public_url host with the listen port.
	Advertise string `yaml:"advertise"`
}

// NodesDisabled is the value of nodes.listen that turns edge nodes off.
const NodesDisabled = "off"

// Node configures an edge node.
type Node struct {
	// Name is proposed to the controller when joining. Default: the hostname.
	Name string `yaml:"name"`
	// StateFile holds the node's identity and pinned controller. Default
	// <data_dir>/node/state.json.
	StateFile string `yaml:"state_file"`
}

// Egress configures the proxy that is the sandboxes' only way out.
type Egress struct {
	// Disabled turns interception off: sandboxes then have no network access at all.
	Disabled bool `yaml:"disabled"`
	// Ports the node listens on.
	ProxyPort    int `yaml:"proxy_port"`    // transparent, receives redirected TCP
	ExplicitPort int `yaml:"explicit_port"` // HTTP proxy for HTTPS_PROXY
	DNSPort      int `yaml:"dns_port"`      // receives redirected DNS
	// DNSUpstream is the resolver used for sandboxes' queries. Default: the
	// first nameserver in the server's /etc/resolv.conf.
	DNSUpstream string `yaml:"dns_upstream"`
	// AllowPrivate permits sandboxes on this node to reach private-network
	// destinations (RFC 1918, 100.64.0.0/10, fc00::/7) matching any entry:
	// exact hostnames, "*.domain" wildcards, IP addresses, or CIDRs.
	// Loopback, link-local (including cloud metadata), the guest pool, and
	// this host's own interface addresses remain unconditionally blocked.
	AllowPrivate []string `yaml:"allow_private"`
}

// Secrets configures secret storage.
type Secrets struct {
	// MasterKeyFile holds the base64 master key. AGENTHOLD_MASTER_KEY takes
	// precedence. Default <data_dir>/master.key, created on first start.
	MasterKeyFile string `yaml:"master_key_file"`
}

// MinMemoryMB is the smallest guest memory that can run an agent harness;
// smaller guests are OOM-killed. API validation, config validation and the
// start check all use it.
const MinMemoryMB = 1024

// DefaultGitHubReleasesURL is the default GitHub Releases download base URL for
// content-addressed guest assets.
const DefaultGitHubReleasesURL = "https://github.com/gempir/agenthold/releases/download"

// Sandbox configures agent sandboxes.
type Sandbox struct {
	// Driver selects the built-in local node: "auto" (default: firecracker
	// when /dev/kvm is present, otherwise no local node), "firecracker",
	// "none" (agents only run on edge nodes) or "fake" (in-process, for UI
	// development and tests).
	Driver string `yaml:"driver"`
	// Defaults and upper bounds for agent resources.
	DefaultCPUs     float64     `yaml:"default_cpus"`
	DefaultMemoryMB int64       `yaml:"default_memory_mb"`
	MaxCPUs         float64     `yaml:"max_cpus"`
	MaxMemoryMB     int64       `yaml:"max_memory_mb"`
	Firecracker     Firecracker `yaml:"firecracker"`
	// NetworkPool is divided into isolated /30 networks, one per agent.
	NetworkPool string `yaml:"network_pool"`
	// FakeDir is where the fake driver keeps sandbox home directories.
	FakeDir string `yaml:"fake_dir"`
	// TunnelListen is the address sandboxd connects to (only reachable from
	// agent networks in a normal deployment). Default ":8090".
	TunnelListen string `yaml:"tunnel_listen"`
	// IdleCheckInterval is how often idle agents are looked for. Default 30s.
	IdleCheckInterval time.Duration `yaml:"idle_check_interval"`
	// Resources configures automatic thread pausing when a host node's CPU or
	// memory runs low, so turns wait instead of starving each other or timing
	// out while waking sandboxes.
	Resources SandboxResources `yaml:"resources"`
	// Cache configures the node-local shared package and build cache shared
	// across agents running on this node (default 20 GiB).
	Cache SharedCache `yaml:"cache"`
	// SandboxdPath is the binary every machine boots as its sandboxd (its initramfs /init). It is
	// the agenthold binary itself, which is also sandboxd; release builds always use their own
	// executable. Default: the running executable. Development only: another static Linux
	// agenthold build, for example a cross-compiled one.
	SandboxdPath string `yaml:"sandboxd_path"`
}

// SandboxResources configures host resource pressure protection for threads.
type SandboxResources struct {
	// Enabled turns automatic pausing on or off. Default: true.
	Enabled *bool `yaml:"enabled"`
	// CheckInterval is how often connected nodes' CPU and memory are sampled. Default: 5s.
	CheckInterval time.Duration `yaml:"check_interval"`
	// CPUPausePercent pauses threads when host CPU usage reaches or exceeds
	// this percentage (0 disables the CPU check). Default: 90.
	CPUPausePercent *float64 `yaml:"cpu_pause_percent"`
	// CPUResumePercent resumes paused threads once host CPU usage falls to
	// or below this percentage (must be less than cpu_pause_percent). Default: 75.
	CPUResumePercent *float64 `yaml:"cpu_resume_percent"`
	// MemoryPausePercent pauses threads when host memory usage reaches or
	// exceeds this percentage (0 disables the memory percentage check). Default: 90.
	MemoryPausePercent *float64 `yaml:"memory_pause_percent"`
	// MemoryResumePercent resumes paused threads once host memory usage falls
	// to or below this percentage (must be less than memory_pause_percent). Default: 80.
	MemoryResumePercent *float64 `yaml:"memory_resume_percent"`
	// MinAvailableMemoryMB pauses threads when available host memory drops
	// below this many MiB (0 disables the absolute floor). Default: 512.
	MinAvailableMemoryMB *int64 `yaml:"min_available_memory_mb"`
	// PreemptAfter is how long a node must stay continuously under pressure
	// before an excess running turn (beyond 1 active) is paused. Default: 15s.
	PreemptAfter time.Duration `yaml:"preempt_after"`
	// ResumeStagger is the minimum delay between resuming consecutive paused
	// turns on the same node after resources recover. Default: 5s.
	ResumeStagger time.Duration `yaml:"resume_stagger"`
}

// IsEnabled reports whether automatic resource pausing is enabled.
func (r SandboxResources) IsEnabled() bool { return r.Enabled == nil || *r.Enabled }

// DefaultCacheBudgetGB is the default disk budget for a node's shared cache.
const DefaultCacheBudgetGB int64 = 20

// DefaultCachePort is the default node-local HTTP port for direct shared cache endpoints.
const DefaultCachePort = 15003

// SharedCache configures the node-local cache shared across all agents on this node.
type SharedCache struct {
	// BudgetGB caps the disk space this node's shared cache may occupy in GiB.
	// Default: 20. Set to 0 to disable the shared cache.
	BudgetGB *int64 `yaml:"budget_gb"`
	// Port is the node-local HTTP port sandboxes use for direct build/mirror caches
	// (such as Go's GOCACHEPROG and uv Python standalone builds). Default: 15003.
	Port int `yaml:"port"`
	// Dir is where cached artifacts are stored on disk. Default: <data_dir>/shared-cache.
	Dir string `yaml:"dir"`
}

// BudgetBytes returns the configured budget in bytes (0 when disabled).
func (c SharedCache) BudgetBytes() int64 {
	if c.BudgetGB == nil {
		return DefaultCacheBudgetGB << 30
	}
	if *c.BudgetGB <= 0 {
		return 0
	}
	return *c.BudgetGB << 30
}

// Enabled reports whether the node's shared cache is enabled.
func (c SharedCache) Enabled() bool { return c.BudgetBytes() > 0 }

// Firecracker configures the microVM runtime. Release builds extract the
// runtime artifacts automatically; explicit paths support development builds.
type Firecracker struct {
	Binary         string `yaml:"binary"`
	Jailer         string `yaml:"jailer"`
	Kernel         string `yaml:"kernel"`
	BaseImage      string `yaml:"base_image"`
	HarnessesImage string `yaml:"harnesses_image"`
	// AssetsURL is where a release build fetches its guest kernel and base image from when they
	// are not on disk yet: the /dl/ root (ending in "/") of a host that serves this architecture's
	// assets, for example https://agents.example.com/dl/. The files are checked against the asset
	// manifests that source publishes, so it must be one you trust. Default: the controller an edge
	// node joined. AGENTHOLD_FIRECRACKER_ASSETS_URL overrides it.
	AssetsURL string `yaml:"assets_url"`
	// BaseURL is the former name of AssetsURL (a /dl/ root), used when AssetsURL is empty.
	BaseURL string `yaml:"base_url"`
	// GitHubReleasesURL is the GitHub Releases download base URL used as a built-in fallback
	// source for content-addressed guest assets (`asset-<kind>-<key>`) when they are not in
	// data_dir, AssetsURL, or the joined controller. Default:
	// https://github.com/gempir/agenthold/releases/download. Set to "off" or "none" to disable
	// GitHub fallback (for air-gapped hosts). AGENTHOLD_FIRECRACKER_GITHUB_RELEASES_URL overrides it.
	GitHubReleasesURL string `yaml:"github_releases_url"`
	OverlayGB         int64  `yaml:"overlay_gb"`
	HomeGB            int64  `yaml:"home_gb"`
	// Snapshots: sleep keeps a machine's memory (a Firecracker snapshot next
	// to its disks) and wake resumes its processes; false makes sleep a
	// shutdown and wake a boot. Default: on, except on a host that is itself a
	// virtual machine. There a resumed guest faults its memory back in 4 KiB
	// pages from the snapshot file, each fault a nested exit, and runs 20 to
	// 400 times slower for minutes (a harness took 111 s to start), while a
	// cold boot takes half a second.
	Snapshots *bool `yaml:"snapshots"`
	// TransparentHugepages is what the node does with the host's transparent
	// huge pages at start: "always" (default) switches them to always, so
	// guest memory is faulted in 2 MiB pages; "keep" leaves the host setting.
	TransparentHugepages string `yaml:"transparent_hugepages"`
	// SnapshotMaxGB caps the disk space all snapshots of this node take
	// (default 0: no cap). Beyond it a machine sleeps without its memory.
	SnapshotMaxGB int64 `yaml:"snapshot_max_gb"`
	// SnapshotReserveGB is the free space a snapshot must leave on the data
	// filesystem (default 2).
	SnapshotReserveGB int64 `yaml:"snapshot_reserve_gb"`
	// Balloon inflates a virtio balloon before a snapshot so the guest's
	// free memory is not written. Default true.
	Balloon *bool `yaml:"balloon"`
}

// SnapshotsEnabled reports whether sleep keeps memory. nested names the
// hypervisor the host runs under ("" on bare metal); it decides the default.
func (f Firecracker) SnapshotsEnabled(nested string) bool {
	if f.Snapshots != nil {
		return *f.Snapshots
	}
	return nested == ""
}

// BalloonEnabled reports whether VMs get a balloon for snapshots.
func (f Firecracker) BalloonEnabled() bool { return f.Balloon == nil || *f.Balloon }

// Auth configures sign-in.
type Auth struct {
	Providers []Provider `yaml:"providers"`
	// Local is the one local admin who signs in with username and password.
	Local *Local `yaml:"local"`
	// SessionTTL is how long a browser session lasts without use. Default 30 days.
	SessionTTL time.Duration `yaml:"session_ttl"`
	// SessionMaxAge is the longest a browser session lasts however much it
	// is used; then the user signs in again, which re-evaluates their role.
	// Default 7 days.
	SessionMaxAge time.Duration `yaml:"session_max_age"`
	// Admins are the verified e-mail addresses of users who get the Admin
	// role. The local admin (auth.local) always is one.
	Admins []string `yaml:"admins"`
	// DefaultRole is the role of a user no rule gives one (see docs/auth):
	// a role name, or disabled for none. Default disabled. A provider's
	// default_role takes precedence for its users.
	DefaultRole Role `yaml:"default_role"`
	// UserMaxAgents is how many agents (templates and clones included) a
	// user with the agents.create permission may own. Default 2; 0 means
	// none. The agents.unlimited permission (admins) lifts it.
	UserMaxAgents *int `yaml:"user_max_agents"`
}

// Role names a role (internal/authz): admin and user are built in, admins
// define more in the UI. Configuration may name a role before it is defined;
// it grants nothing until then. "disabled" is not a role: it means none.
type Role string

// Built-in role names.
const (
	// RoleDisabled is no role at all: the user signs in but may do nothing.
	RoleDisabled Role = "disabled"
	// RoleUser uses its own, shared and team agents.
	RoleUser Role = "user"
	// RoleAdmin has every permission.
	RoleAdmin Role = "admin"
)

var roleNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.:-]{0,62}$`)

// ParseRole reads a role name, case-insensitively ("Admin" is admin): up to
// 63 lowercase letters, digits and _ . : -, starting with a letter or digit.
func ParseRole(s string) (Role, bool) {
	r := strings.ToLower(strings.TrimSpace(s))
	if !roleNameRe.MatchString(r) {
		return "", false
	}
	return Role(r), true
}

// UnmarshalYAML accepts role names in any case.
func (r *Role) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	if s == "" {
		*r = ""
		return nil
	}
	role, ok := ParseRole(s)
	if !ok {
		return fmt.Errorf("line %d: invalid role name %q (lowercase letters, digits and _ . : -)", n.Line, s)
	}
	*r = role
	return nil
}

// Local is the local admin account.
type Local struct {
	Username string `yaml:"username"`
	// PasswordHash is an argon2id hash from `agenthold hash-password`.
	PasswordHash string `yaml:"password_hash"`
}

// LocalProviderID is the identity provider id of the local admin. Configured
// providers cannot use it.
const LocalProviderID = "local"

// SignInConfigured reports whether anybody can sign in.
func (a Auth) SignInConfigured() bool { return a.Local != nil || len(a.Providers) > 0 }

// ProviderType is the kind of identity provider.
type ProviderType string

// Provider types.
const (
	ProviderOIDC   ProviderType = "oidc"
	ProviderGitHub ProviderType = "github"
)

// Provider configures one identity provider.
type Provider struct {
	// ID is used in URLs (/api/v1/auth/login/{id}) and stored with each identity.
	// Changing it detaches existing users from this provider.
	ID           string       `yaml:"id"`
	Type         ProviderType `yaml:"type"`
	Name         string       `yaml:"name"`
	ClientID     string       `yaml:"client_id"`
	ClientSecret string       `yaml:"client_secret"`
	Scopes       []string     `yaml:"scopes"`

	// OIDC: the issuer the ID tokens carry.
	Issuer string `yaml:"issuer"`
	// OIDC: optional URL the server uses to fetch discovery, when the issuer
	// is not reachable from the server under its public name (for example
	// Keycloak in the dev compose stack).
	DiscoveryURL string `yaml:"discovery_url"`

	// GitHub: overrides for GitHub Enterprise Server. Defaults to github.com.
	GitHubURL    string `yaml:"github_url"`
	GitHubAPIURL string `yaml:"github_api_url"`
	// GitHubAllowedIDs optionally restricts sign-in to these immutable GitHub user IDs,
	// which get at least the User role. An empty list allows any GitHub account to
	// sign in (with the role the other rules give it).
	GitHubAllowedIDs []string `yaml:"github_allowed_ids"`
	// GitHubRoles gives GitHub accounts roles by their immutable numeric
	// user id (logins can be renamed and then taken by somebody else):
	// {admin: ["9765622"], user: [...], ops: [...], disabled: [...]}. An
	// account may be listed under several roles (not with disabled). An
	// account listed here may sign in even when github_allowed_ids does not
	// list it.
	GitHubRoles map[Role][]string `yaml:"github_roles"`

	// OIDC: a JMESPath expression evaluated over the ID token's claims (and,
	// when it yields nothing there, the userinfo response) that returns the
	// user's role, like Grafana's role_attribute_path:
	// contains(roles[*], 'admin') && 'Admin' || 'User', or a list of roles,
	// such as Keycloak client roles: resource_access.agenthold.roles.
	RoleAttributePath string `yaml:"role_attribute_path"`
	// OIDC: refuse sign-in when role_attribute_path yields no valid role,
	// instead of falling back to the default role.
	RoleAttributeStrict bool `yaml:"role_attribute_strict"`

	// DefaultRole is the role of this provider's users no rule gives one.
	// Default: auth.default_role.
	DefaultRole Role `yaml:"default_role"`
}

// Load reads the config file named by AGENTHOLD_CONFIG (optional) and applies
// environment overrides and defaults.
func Load() (*Config, error) {
	cfg := &Config{}
	if path := os.Getenv("AGENTHOLD_CONFIG"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read config: %w", err)
		}
		if err := Parse(data, cfg); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	applyEnv(cfg)
	ApplyDefaults(cfg)
	return cfg, cfg.Validate()
}

// envRef matches ${VAR}, ${VAR:-default} and the escape $${...}.
var envRef = regexp.MustCompile(`\$?\$\{([^}]*)\}`)

// Parse decodes YAML into cfg after expanding ${VAR} references. Only the
// braced form is expanded, so values like argon2id hashes keep their "$"
// characters; write $${VAR} for a literal ${VAR}.
func Parse(data []byte, cfg *Config) error {
	expanded := envRef.ReplaceAllStringFunc(string(data), func(m string) string {
		if strings.HasPrefix(m, "$$") {
			return m[1:]
		}
		k := m[2 : len(m)-1]
		// ${VAR:-default}
		if name, def, ok := strings.Cut(k, ":-"); ok {
			if v := os.Getenv(name); v != "" {
				return v
			}
			return def
		}
		return os.Getenv(k)
	})
	dec := yaml.NewDecoder(strings.NewReader(expanded))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func applyEnv(cfg *Config) {
	set := func(dst *string, key string) {
		if v := os.Getenv(key); v != "" {
			*dst = v
		}
	}
	set(&cfg.Listen, "AGENTHOLD_LISTEN")
	set(&cfg.PublicURL, "AGENTHOLD_PUBLIC_URL")
	set(&cfg.DataDir, "AGENTHOLD_DATA_DIR")
	set(&cfg.LegacyDatabase.URL, "AGENTHOLD_DATABASE_URL")
	set(&cfg.DevProxy, "AGENTHOLD_DEV_PROXY")
	set(&cfg.Preview.HostSuffix, "AGENTHOLD_PREVIEW_HOST_SUFFIX")
	set(&cfg.Sandbox.Firecracker.BaseURL, "AGENTHOLD_FIRECRACKER_BASE_URL")
	set(&cfg.Sandbox.Firecracker.AssetsURL, "AGENTHOLD_FIRECRACKER_ASSETS_URL")
	if v := strings.TrimSpace(os.Getenv("AGENTHOLD_CACHE_BUDGET_GB")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			cfg.Sandbox.Cache.BudgetGB = int64Ptr(n)
		}
	}
	set(&cfg.Sandbox.Firecracker.GitHubReleasesURL, "AGENTHOLD_FIRECRACKER_GITHUB_RELEASES_URL")
	if cfg.DevProxy == "off" { // serve the embedded build even if the file sets a dev proxy
		cfg.DevProxy = ""
	}
}

// ApplyDefaults fills unset fields with defaults.
func ApplyDefaults(cfg *Config) {
	if cfg.Listen == "" {
		cfg.Listen = ":8080"
	}
	if cfg.PublicURL == "" {
		cfg.PublicURL = "http://localhost:8080"
	}
	cfg.PublicURL = strings.TrimRight(cfg.PublicURL, "/")
	if cfg.DataDir == "" {
		cfg.DataDir = "data"
	}

	sb := &cfg.Sandbox
	if sb.Driver == "" {
		sb.Driver = "auto"
	}
	if sb.DefaultCPUs == 0 {
		sb.DefaultCPUs = 2
	}
	if sb.DefaultMemoryMB == 0 {
		sb.DefaultMemoryMB = 4096
	}
	if sb.MaxCPUs == 0 {
		sb.MaxCPUs = 8
	}
	if sb.MaxMemoryMB == 0 {
		sb.MaxMemoryMB = 16384
	}
	if sb.FakeDir == "" {
		sb.FakeDir = filepath.Join(cfg.DataDir, "fake-sandboxes")
	}
	if sb.NetworkPool == "" {
		sb.NetworkPool = "10.213.0.0/16"
	}
	res := &sb.Resources
	if res.Enabled == nil {
		res.Enabled = boolPtr(true)
	}
	if res.CheckInterval == 0 {
		res.CheckInterval = 5 * time.Second
	}
	if res.CPUPausePercent == nil {
		res.CPUPausePercent = float64Ptr(90)
	}
	if res.CPUResumePercent == nil {
		res.CPUResumePercent = float64Ptr(75)
	}
	if res.MemoryPausePercent == nil {
		res.MemoryPausePercent = float64Ptr(90)
	}
	if res.MemoryResumePercent == nil {
		res.MemoryResumePercent = float64Ptr(80)
	}
	if res.MinAvailableMemoryMB == nil {
		res.MinAvailableMemoryMB = int64Ptr(512)
	}
	if res.PreemptAfter == 0 {
		res.PreemptAfter = 15 * time.Second
	}
	if res.ResumeStagger == 0 {
		res.ResumeStagger = 5 * time.Second
	}
	cache := &sb.Cache
	if cache.BudgetGB == nil {
		cache.BudgetGB = int64Ptr(DefaultCacheBudgetGB)
	}
	if cache.Port == 0 {
		cache.Port = DefaultCachePort
	}
	if cache.Dir == "" {
		cache.Dir = filepath.Join(cfg.DataDir, "shared-cache")
	}
	fc := &sb.Firecracker
	if fc.Binary == "" {
		fc.Binary = filepath.Join(cfg.DataDir, "runtime", "firecracker")
	}
	if fc.Jailer == "" {
		fc.Jailer = filepath.Join(cfg.DataDir, "runtime", "jailer")
	}
	if fc.Kernel == "" {
		fc.Kernel = filepath.Join(cfg.DataDir, "runtime", "vmlinux")
	}
	if fc.BaseImage == "" {
		fc.BaseImage = filepath.Join(cfg.DataDir, "base", "base.ext4")
	}
	if fc.GitHubReleasesURL == "" {
		fc.GitHubReleasesURL = DefaultGitHubReleasesURL
	}
	if fc.OverlayGB == 0 {
		fc.OverlayGB = 8
	}
	if fc.HomeGB == 0 {
		fc.HomeGB = 10
	}
	if fc.SnapshotReserveGB == 0 {
		fc.SnapshotReserveGB = 2
	}
	if sb.IdleCheckInterval == 0 {
		sb.IdleCheckInterval = 30 * time.Second
	}
	if sb.TunnelListen == "" {
		sb.TunnelListen = ":8090"
	}
	if sb.SandboxdPath == "" {
		if exe, err := os.Executable(); err == nil {
			if real, err := filepath.EvalSymlinks(exe); err == nil {
				exe = real
			}
			sb.SandboxdPath = exe
		}
	}
	eg := &cfg.Egress
	if eg.ProxyPort == 0 {
		eg.ProxyPort = 15001
	}
	if eg.ExplicitPort == 0 {
		eg.ExplicitPort = 15002
	}
	if eg.DNSPort == 0 {
		eg.DNSPort = 15053
	}
	if cfg.Secrets.MasterKeyFile == "" {
		cfg.Secrets.MasterKeyFile = filepath.Join(cfg.DataDir, "master.key")
	}
	if cfg.Nodes.Listen == "" {
		cfg.Nodes.Listen = ":8091"
	}
	if cfg.Nodes.Advertise == "" && cfg.Nodes.Listen != NodesDisabled {
		if u, err := url.Parse(cfg.PublicURL); err == nil && u.Hostname() != "" {
			if _, port, err := net.SplitHostPort(cfg.Nodes.Listen); err == nil {
				cfg.Nodes.Advertise = net.JoinHostPort(u.Hostname(), port)
			}
		}
	}
	if cfg.Node.StateFile == "" {
		cfg.Node.StateFile = filepath.Join(cfg.DataDir, "node", "state.json")
	}
	if cfg.Node.Name == "" {
		cfg.Node.Name, _ = os.Hostname()
	}
	if cfg.Auth.SessionTTL == 0 {
		cfg.Auth.SessionTTL = 30 * 24 * time.Hour
	}
	if cfg.Auth.SessionMaxAge == 0 {
		cfg.Auth.SessionMaxAge = 7 * 24 * time.Hour
	}
	if cfg.Auth.DefaultRole == "" {
		cfg.Auth.DefaultRole = RoleDisabled
	}
	if cfg.Auth.UserMaxAgents == nil {
		cfg.Auth.UserMaxAgents = intPtr(2)
	}
	if gh := &cfg.Git.GitHub; gh.Enabled() {
		if len(gh.Scopes) == 0 {
			gh.Scopes = []string{"repo", "read:org", "workflow", "gist"}
		}
		if gh.URL == "" {
			gh.URL = "https://github.com"
		}
		gh.URL = strings.TrimRight(gh.URL, "/")
		if gh.APIURL == "" {
			if gh.URL == "https://github.com" {
				gh.APIURL = "https://api.github.com"
			} else {
				gh.APIURL = gh.URL + "/api/v3"
			}
		}
		gh.APIURL = strings.TrimRight(gh.APIURL, "/")
	}
	for i := range cfg.Auth.Providers {
		p := &cfg.Auth.Providers[i]
		if p.Name == "" {
			p.Name = p.ID
		}
		if len(p.Scopes) == 0 {
			switch p.Type {
			case ProviderOIDC:
				p.Scopes = []string{"openid", "profile", "email"}
			case ProviderGitHub:
				p.Scopes = []string{"read:user", "user:email"}
			}
		}
		if p.Type == ProviderGitHub {
			if p.GitHubURL == "" {
				p.GitHubURL = "https://github.com"
			}
			if p.GitHubAPIURL == "" {
				p.GitHubAPIURL = "https://api.github.com"
			}
		}
	}
}

// Validate reports configuration errors.
func (c *Config) Validate() error {
	var errs []error
	sb := c.Sandbox
	if sb.DefaultMemoryMB < MinMemoryMB || sb.MaxMemoryMB < MinMemoryMB {
		errs = append(errs, fmt.Errorf("sandbox.default_memory_mb and max_memory_mb: must be at least %d", MinMemoryMB))
	} else if sb.DefaultMemoryMB > sb.MaxMemoryMB {
		errs = append(errs, errors.New("sandbox.default_memory_mb: must not exceed max_memory_mb"))
	}
	if sb.DefaultCPUs < 1 || sb.MaxCPUs < 1 {
		errs = append(errs, errors.New("sandbox.default_cpus and max_cpus: must be at least 1"))
	} else if sb.DefaultCPUs > sb.MaxCPUs {
		errs = append(errs, errors.New("sandbox.default_cpus: must not exceed max_cpus"))
	}
	errs = append(errs, sb.Resources.validate()...)
	if u := c.LegacyDatabase.URL; u != "" && u != c.DatabasePath() && u != "sqlite:"+c.DatabasePath() {
		errs = append(errs, fmt.Errorf("database.url (AGENTHOLD_DATABASE_URL) was removed: the database is %s; move it there and remove the setting", c.DatabasePath()))
	}
	if u, err := url.Parse(c.PublicURL); err != nil {
		errs = append(errs, fmt.Errorf("public_url: %w", err))
	} else if err := ValidateHostSuffix(c.Preview.HostSuffix, u.Hostname()); err != nil {
		errs = append(errs, fmt.Errorf("preview.host_suffix: %w", err))
	}
	switch c.Sandbox.Driver {
	case "auto", "firecracker", "none", "fake":
	default:
		errs = append(errs, fmt.Errorf("sandbox.driver: unknown driver %q (want auto, firecracker, none or fake)", c.Sandbox.Driver))
	}
	if c.Nodes.Listen != NodesDisabled {
		if _, _, err := net.SplitHostPort(c.Nodes.Listen); err != nil {
			errs = append(errs, fmt.Errorf("nodes.listen: want host:port or %q, got %q", NodesDisabled, c.Nodes.Listen))
		}
		if _, _, err := net.SplitHostPort(c.Nodes.Advertise); err != nil {
			errs = append(errs, fmt.Errorf("nodes.advertise: want host:port, got %q", c.Nodes.Advertise))
		}
	}
	if _, ok := ParseRole(string(c.Auth.DefaultRole)); !ok {
		errs = append(errs, fmt.Errorf("auth.default_role: invalid role name %q", c.Auth.DefaultRole))
	}
	if c.Auth.SessionMaxAge < time.Minute {
		errs = append(errs, errors.New("auth.session_max_age: must be at least 1m"))
	}
	if c.Auth.UserMaxAgents == nil || *c.Auth.UserMaxAgents < 0 {
		errs = append(errs, errors.New("auth.user_max_agents: must not be negative"))
	}
	for i, a := range c.Auth.Admins {
		if !strings.Contains(a, "@") {
			errs = append(errs, fmt.Errorf("auth.admins[%d]: want an e-mail address, got %q", i, a))
		}
	}
	if p, err := netip.ParsePrefix(c.Sandbox.NetworkPool); err != nil || !p.Addr().Is4() || p.Bits() < 8 || p.Bits() > 30 || p.Masked() != p {
		errs = append(errs, fmt.Errorf("sandbox.network_pool: want an aligned IPv4 CIDR between /8 and /30, got %q", c.Sandbox.NetworkPool))
	}
	if _, err := ParsePrivateAllowlist(c.Egress.AllowPrivate); err != nil {
		errs = append(errs, err)
	}
	if c.Sandbox.Firecracker.OverlayGB < 1 || c.Sandbox.Firecracker.HomeGB < 1 {
		errs = append(errs, errors.New("sandbox.firecracker: overlay_gb and home_gb must be positive"))
	}
	switch c.Sandbox.Firecracker.TransparentHugepages {
	case "", "always", "keep":
	default:
		errs = append(errs, errors.New(`sandbox.firecracker.transparent_hugepages must be "always" or "keep"`))
	}
	if c.Sandbox.Firecracker.SnapshotMaxGB < 0 || c.Sandbox.Firecracker.SnapshotReserveGB < 0 {
		errs = append(errs, errors.New("sandbox.firecracker: snapshot_max_gb and snapshot_reserve_gb must not be negative"))
	}
	if c.Sandbox.Cache.BudgetGB != nil && *c.Sandbox.Cache.BudgetGB < 0 {
		errs = append(errs, errors.New("sandbox.cache.budget_gb: must not be negative"))
	}
	if c.Sandbox.Cache.Port < 1 || c.Sandbox.Cache.Port > 65535 {
		errs = append(errs, fmt.Errorf("sandbox.cache.port: must be between 1 and 65535, got %d", c.Sandbox.Cache.Port))
	}
	for name, u := range map[string]string{"assets_url": c.Sandbox.Firecracker.AssetsURL, "base_url": c.Sandbox.Firecracker.BaseURL} {
		if p, err := url.Parse(u); u != "" && (err != nil || p.Host == "" || p.User != nil || p.Fragment != "" || p.RawQuery != "" ||
			(p.Scheme != "https" && p.Scheme != "http") || !strings.HasSuffix(p.Path, "/")) {
			errs = append(errs, fmt.Errorf("sandbox.firecracker.%s: want the /dl/ root of an asset source, an absolute HTTP(S) URL without credentials ending in \"/\", got %q", name, u))
		}
	}
	if u := strings.TrimSpace(c.Sandbox.Firecracker.GitHubReleasesURL); u != "" && !strings.EqualFold(u, "off") && !strings.EqualFold(u, "none") {
		if p, err := url.Parse(u); err != nil || p.Host == "" || p.User != nil || p.Fragment != "" || p.RawQuery != "" || (p.Scheme != "https" && p.Scheme != "http") {
			errs = append(errs, fmt.Errorf("sandbox.firecracker.github_releases_url: want an absolute HTTP(S) URL without credentials or \"off\", got %q", u))
		}
	}
	seen := map[string]bool{}
	for i, p := range c.Auth.Providers {
		prefix := fmt.Sprintf("auth.providers[%d]", i)
		if p.ID == "" || strings.ContainsAny(p.ID, "/?#") {
			errs = append(errs, fmt.Errorf("%s: id must be a non-empty URL path segment", prefix))
		}
		if p.ID == LocalProviderID {
			errs = append(errs, fmt.Errorf("%s: id %q is reserved for auth.local", prefix, p.ID))
		}
		if seen[p.ID] {
			errs = append(errs, fmt.Errorf("%s: duplicate id %q", prefix, p.ID))
		}
		seen[p.ID] = true
		if p.ClientID == "" {
			errs = append(errs, fmt.Errorf("%s: client_id is required", prefix))
		}
		switch p.Type {
		case ProviderOIDC:
			if p.Issuer == "" {
				errs = append(errs, fmt.Errorf("%s: issuer is required for oidc", prefix))
			}
			if p.RoleAttributePath != "" {
				if _, err := jmespath.Compile(p.RoleAttributePath); err != nil {
					errs = append(errs, fmt.Errorf("%s.role_attribute_path: %w", prefix, err))
				}
			}
			if p.RoleAttributeStrict && p.RoleAttributePath == "" {
				errs = append(errs, fmt.Errorf("%s.role_attribute_strict: needs role_attribute_path", prefix))
			}
			if len(p.GitHubRoles) > 0 || len(p.GitHubAllowedIDs) > 0 {
				errs = append(errs, fmt.Errorf("%s: github_roles and github_allowed_ids are for github providers", prefix))
			}
		case ProviderGitHub:
			if p.RoleAttributePath != "" || p.RoleAttributeStrict {
				errs = append(errs, fmt.Errorf("%s: role_attribute_path and role_attribute_strict are for oidc providers", prefix))
			}
			errs = append(errs, validateGitHubRoles(prefix, p)...)
		default:
			errs = append(errs, fmt.Errorf("%s: unknown type %q (want oidc or github)", prefix, p.Type))
		}
	}
	if l := c.Auth.Local; l != nil {
		if strings.TrimSpace(l.Username) == "" || len(l.Username) > 256 {
			errs = append(errs, errors.New("auth.local.username: must be 1 to 256 characters"))
		}
		if _, err := password.Parse(l.PasswordHash); err != nil {
			errs = append(errs, fmt.Errorf("auth.local.password_hash: %w", err))
		}
	}
	if gh := c.Git.GitHub; gh.Enabled() {
		for field, raw := range map[string]string{"url": gh.URL, "api_url": gh.APIURL} {
			if err := secureURL(raw); err != nil {
				errs = append(errs, fmt.Errorf("git.github.%s: %w", field, err))
			}
		}
		if strings.ContainsAny(gh.ClientID, " \t\r\n") {
			errs = append(errs, errors.New("git.github.client_id: must not contain whitespace"))
		}
	}
	return errors.Join(errs...)
}

// secureURL accepts an https URL with a host, or http to a loopback host
// (tests and local development): tokens travel to it.
func secureURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%q is not an absolute URL", raw)
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"):
	default:
		return fmt.Errorf("%q must use https", raw)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%q must not carry credentials, a query or a fragment", raw)
	}
	return nil
}

// validateGitHubRoles checks github_roles and github_allowed_ids: numeric
// user ids, and none listed both as disabled and with a role.
func validateGitHubRoles(prefix string, p Provider) []error {
	var errs []error
	for i, id := range p.GitHubAllowedIDs {
		if !numericID(id) {
			errs = append(errs, fmt.Errorf("%s.github_allowed_ids[%d]: want a numeric GitHub user id (logins can be renamed), got %q; find it at https://api.github.com/users/<login>", prefix, i, id))
		}
	}
	roles := make([]Role, 0, len(p.GitHubRoles))
	for role := range p.GitHubRoles {
		roles = append(roles, role)
	}
	slices.Sort(roles)
	disabled := map[string]bool{}
	for _, id := range p.GitHubRoles[RoleDisabled] {
		disabled[strings.TrimSpace(id)] = true
	}
	for _, role := range roles {
		if _, ok := ParseRole(string(role)); !ok {
			errs = append(errs, fmt.Errorf("%s.github_roles: invalid role name %q", prefix, role))
			continue
		}
		for i, id := range p.GitHubRoles[role] {
			id = strings.TrimSpace(id)
			if !numericID(id) {
				errs = append(errs, fmt.Errorf("%s.github_roles.%s[%d]: want a numeric GitHub user id (logins can be renamed), got %q; find it at https://api.github.com/users/<login>", prefix, role, i, id))
				continue
			}
			if role != RoleDisabled && disabled[id] {
				errs = append(errs, fmt.Errorf("%s.github_roles: id %s is listed under both disabled and %s", prefix, id, role))
			}
		}
	}
	return errs
}

func numericID(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 20 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// IsAdminEmail reports whether a verified e-mail address is in auth.admins.
func (a Auth) IsAdminEmail(email string) bool {
	for _, admin := range a.Admins {
		if email != "" && strings.EqualFold(strings.TrimSpace(admin), email) {
			return true
		}
	}
	return false
}

// LocalDriver resolves sandbox.driver "auto" for this host: firecracker when
// kvmAvailable, otherwise "none".
func (s Sandbox) LocalDriver(kvmAvailable bool) string {
	if s.Driver != "auto" {
		return s.Driver
	}
	if kvmAvailable {
		return "firecracker"
	}
	return "none"
}

func (r SandboxResources) validate() []error {
	var errs []error
	if r.CheckInterval < 0 {
		errs = append(errs, errors.New("sandbox.resources.check_interval: must not be negative"))
	}
	if r.PreemptAfter < 0 {
		errs = append(errs, errors.New("sandbox.resources.preempt_after: must not be negative"))
	}
	if r.ResumeStagger < 0 {
		errs = append(errs, errors.New("sandbox.resources.resume_stagger: must not be negative"))
	}
	if r.CPUPausePercent != nil {
		p := *r.CPUPausePercent
		if p < 0 || p > 100 {
			errs = append(errs, errors.New("sandbox.resources.cpu_pause_percent: must be between 0 and 100"))
		} else if p > 0 && r.CPUResumePercent != nil && (*r.CPUResumePercent < 0 || *r.CPUResumePercent >= p) {
			errs = append(errs, errors.New("sandbox.resources.cpu_resume_percent: must be >= 0 and less than cpu_pause_percent"))
		}
	}
	if r.MemoryPausePercent != nil {
		p := *r.MemoryPausePercent
		if p < 0 || p > 100 {
			errs = append(errs, errors.New("sandbox.resources.memory_pause_percent: must be between 0 and 100"))
		} else if p > 0 && r.MemoryResumePercent != nil && (*r.MemoryResumePercent < 0 || *r.MemoryResumePercent >= p) {
			errs = append(errs, errors.New("sandbox.resources.memory_resume_percent: must be >= 0 and less than memory_pause_percent"))
		}
	}
	if r.MinAvailableMemoryMB != nil && *r.MinAvailableMemoryMB < 0 {
		errs = append(errs, errors.New("sandbox.resources.min_available_memory_mb: must not be negative"))
	}
	return errs
}

func intPtr(n int) *int             { return &n }
func int64Ptr(n int64) *int64       { return &n }
func float64Ptr(f float64) *float64 { return &f }
func boolPtr(b bool) *bool          { return &b }
