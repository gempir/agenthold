package nodecache

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// mutableMetadataTTL is how long mutable registry indexes (PyPI simple,
// npm packuments, Go @v/list) stay fresh before conditional ETag/Last-Modified
// revalidation with upstream.
const mutableMetadataTTL = 2 * time.Minute

// Rule describes how a matched HTTP request should be cached.
type Rule struct {
	Ecosystem    string
	Key          string
	Immutable    bool
	TTL          time.Duration
	VerifySHA256 string // non-empty: verify body SHA-256 hex digest before committing
}

var (
	sha256BlobRe   = regexp.MustCompile(`(?:^|/)blobs/sha256:([0-9a-f]{64})(?:/|$)`)
	sha256PathRe   = regexp.MustCompile(`(?:^|/)blobs/sha256/[0-9a-f]{2}/([0-9a-f]{64})/data$`)
	sha256DigestRe = regexp.MustCompile(`(?:^|/)manifests/sha256:([0-9a-f]{64})$`)
	sha256QueryRe  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// HandlesHost reports whether the egress proxy should terminate TLS for host
// so cacheable package/registry downloads can be shared across agents on the
// same node.
func HandlesHost(host string) bool {
	h := normalizeHost(host)
	switch h {
	// Go modules, sumdb, toolchains.
	case "proxy.golang.org", "sum.golang.org", "go.dev", "dl.google.com":
		return true
	// Docker / OCI registries and blob CDNs.
	case "registry-1.docker.io",
		"production.cloudflare.docker.com",
		"ghcr.io",
		"pkg-containers.githubusercontent.com",
		"gcr.io",
		"quay.io",
		"cdn.quay.io", "cdn01.quay.io", "cdn02.quay.io", "cdn03.quay.io",
		"mcr.microsoft.com",
		"registry.k8s.io",
		"public.ecr.aws":
		return true
	// Python / pip / uv.
	case "files.pythonhosted.org", "pypi.org", "www.python.org", "python.org":
		return true
	// JavaScript: bun, npm, pnpm, Node.js.
	case "registry.npmjs.org", "registry.yarnpkg.com", "npm.jsr.io", "nodejs.org", "bun.sh":
		return true
	}
	// Suffix matches for OCI registry blob CDNs.
	switch {
	case strings.HasSuffix(h, ".r2.cloudflarestorage.com") && strings.HasPrefix(h, "docker-images-prod."):
		return true
	case strings.HasSuffix(h, ".data.mcr.microsoft.com"):
		return true
	case strings.HasSuffix(h, ".pkg.dev"):
		return true
	case strings.HasPrefix(h, "prod-registry-k8s-io-") && strings.HasSuffix(h, ".amazonaws.com"):
		return true
	}
	return false
}

// Match classifies an HTTP request and returns its caching rule, or (Rule{}, false)
// when the request should bypass the cache.
func Match(host string, u *url.URL, hdr http.Header) (Rule, bool) {
	if u == nil {
		return Rule{}, false
	}
	h := normalizeHost(host)
	p := u.Path

	// --- Go ---
	switch h {
	case "proxy.golang.org":
		if strings.Contains(p, "/@v/") {
			switch {
			case strings.HasSuffix(p, ".zip"), strings.HasSuffix(p, ".mod"), strings.HasSuffix(p, ".info"):
				return Rule{Ecosystem: EcosystemGo, Key: "http/go/" + h + p, Immutable: true}, true
			case strings.HasSuffix(p, "/list"):
				return Rule{Ecosystem: EcosystemGo, Key: "http/go/" + h + p, TTL: mutableMetadataTTL}, true
			}
		}
		if strings.HasSuffix(p, "/@latest") {
			return Rule{Ecosystem: EcosystemGo, Key: "http/go/" + h + p, TTL: mutableMetadataTTL}, true
		}
		return Rule{}, false
	case "sum.golang.org":
		if strings.HasPrefix(p, "/lookup/") || strings.HasPrefix(p, "/tile/") {
			return Rule{Ecosystem: EcosystemGo, Key: "http/go/" + h + p, Immutable: true}, true
		}
		return Rule{}, false
	case "go.dev":
		if strings.HasPrefix(p, "/dl/") && isArchivePath(p) {
			return Rule{Ecosystem: EcosystemGo, Key: "http/go/" + h + p, Immutable: true}, true
		}
		return Rule{}, false
	case "dl.google.com":
		if strings.HasPrefix(p, "/go/") && isArchivePath(p) {
			return Rule{Ecosystem: EcosystemGo, Key: "http/go/" + h + p, Immutable: true}, true
		}
		return Rule{}, false
	}

	// --- Python / pip / uv ---
	switch h {
	case "files.pythonhosted.org":
		if strings.HasPrefix(p, "/packages/") {
			return Rule{Ecosystem: EcosystemPython, Key: "http/python/" + h + p, Immutable: true}, true
		}
		return Rule{}, false
	case "pypi.org":
		if strings.HasPrefix(p, "/simple/") || (strings.HasPrefix(p, "/pypi/") && strings.HasSuffix(p, "/json")) {
			accept := normalizeAccept(hdr.Get("Accept"))
			return Rule{
				Ecosystem: EcosystemPython,
				Key:       "http/python/" + h + p + "|accept=" + accept,
				TTL:       mutableMetadataTTL,
			}, true
		}
		return Rule{}, false
	case "www.python.org", "python.org":
		if strings.HasPrefix(p, "/ftp/python/") && isArchivePath(p) {
			return Rule{Ecosystem: EcosystemPython, Key: "http/python/python.org" + p, Immutable: true}, true
		}
		return Rule{}, false
	}

	// --- JS (bun, npm, pnpm, Node.js) ---
	switch h {
	case "registry.npmjs.org", "registry.yarnpkg.com", "npm.jsr.io":
		// Tarballs are immutable across npm, pnpm, and bun; share registry.npmjs.org
		// and registry.yarnpkg.com tarballs under the same canonical key!
		canonicalHost := h
		if h == "registry.yarnpkg.com" {
			canonicalHost = "registry.npmjs.org"
		}
		if strings.Contains(p, "/-/") && strings.HasSuffix(p, ".tgz") {
			return Rule{
				Ecosystem: EcosystemJS,
				Key:       "http/js/" + canonicalHost + p,
				Immutable: true,
			}, true
		}
		// Packument metadata: skip special API endpoints like /-/v1/search or /-/npm/v1/security.
		if p != "" && p != "/" && !strings.HasPrefix(p, "/-/") && !strings.Contains(p, "/-/") && u.RawQuery == "" {
			accept := normalizeAccept(hdr.Get("Accept"))
			return Rule{
				Ecosystem: EcosystemJS,
				Key:       "http/js/" + canonicalHost + p + "|accept=" + accept,
				TTL:       mutableMetadataTTL,
			}, true
		}
		return Rule{}, false
	case "nodejs.org":
		if strings.HasPrefix(p, "/dist/") && isArchivePath(p) {
			return Rule{Ecosystem: EcosystemJS, Key: "http/js/" + h + p, Immutable: true}, true
		}
		return Rule{}, false
	case "bun.sh":
		if strings.HasPrefix(p, "/download/") {
			return Rule{Ecosystem: EcosystemJS, Key: "http/js/" + h + p, Immutable: true}, true
		}
		return Rule{}, false
	}

	// --- Docker / OCI registries & blob CDNs ---
	if isDockerHost(h) {
		// Content-addressed layer/config blobs (strip ephemeral signed-URL query
		// parameters and normalize to sha256 digest, verified on write).
		if digest := extractOCIDigest(p, u.Query()); digest != "" {
			return Rule{
				Ecosystem:    EcosystemDocker,
				Key:          "http/docker/blob/sha256:" + digest,
				Immutable:    true,
				VerifySHA256: digest,
			}, true
		}
		// Content-addressed manifests (by digest, not mutable tag).
		if m := sha256DigestRe.FindStringSubmatch(p); len(m) == 2 {
			accept := normalizeAccept(hdr.Get("Accept"))
			return Rule{
				Ecosystem:    EcosystemDocker,
				Key:          "http/docker/manifest/" + h + p + "|accept=" + accept,
				Immutable:    true,
				VerifySHA256: m[1],
			}, true
		}
	}

	return Rule{}, false
}

func isDockerHost(h string) bool {
	switch h {
	case "registry-1.docker.io",
		"production.cloudflare.docker.com",
		"ghcr.io",
		"pkg-containers.githubusercontent.com",
		"gcr.io",
		"quay.io",
		"cdn.quay.io", "cdn01.quay.io", "cdn02.quay.io", "cdn03.quay.io",
		"mcr.microsoft.com",
		"registry.k8s.io",
		"public.ecr.aws":
		return true
	}
	return (strings.HasSuffix(h, ".r2.cloudflarestorage.com") && strings.HasPrefix(h, "docker-images-prod.")) ||
		strings.HasSuffix(h, ".data.mcr.microsoft.com") ||
		strings.HasSuffix(h, ".pkg.dev") ||
		(strings.HasPrefix(h, "prod-registry-k8s-io-") && strings.HasSuffix(h, ".amazonaws.com"))
}

func extractOCIDigest(path string, query url.Values) string {
	if m := sha256BlobRe.FindStringSubmatch(path); len(m) == 2 {
		return m[1]
	}
	if m := sha256PathRe.FindStringSubmatch(path); len(m) == 2 {
		return m[1]
	}
	// Some CDNs (e.g. Docker Hub R2 / Cloudflare) carry the digest as the final
	// path segment or in a `sha256` / `digest` parameter, or under `/registry/v2/blobs/sha256/...`.
	if strings.Contains(path, "/blobs/") || strings.Contains(path, "registry") {
		if d := query.Get("digest"); strings.HasPrefix(d, "sha256:") {
			hexPart := strings.TrimPrefix(d, "sha256:")
			if sha256QueryRe.MatchString(hexPart) {
				return hexPart
			}
		}
	}
	return ""
}

func isArchivePath(p string) bool {
	for _, ext := range []string{".tar.gz", ".tgz", ".tar.xz", ".tar.zst", ".zip", ".whl", ".pkg", ".msi", ".deb"} {
		if strings.HasSuffix(p, ext) {
			return true
		}
	}
	return false
}

func normalizeHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	host = strings.TrimSuffix(host, ".")
	if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.Contains(host[i:], "]") {
		host = host[:i]
	}
	return host
}

func normalizeAccept(v string) string {
	v = strings.TrimSpace(strings.ToLower(v))
	if len(v) > 128 {
		v = v[:128]
	}
	return v
}
