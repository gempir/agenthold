package runtimeassets

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
)

// DefaultGitHubReleasesURL is the default GitHub Releases download base URL for
// content-addressed guest assets (`asset-<kind>-<key>/<kind>-<arch>-<key>.{json,zst}`).
const DefaultGitHubReleasesURL = "https://github.com/gempir/agenthold/releases/download"

type assetSourceKind int

const (
	sourceDL assetSourceKind = iota
	sourceGitHub
)

type assetSource struct {
	kind assetSourceKind
	root string
}

func (s assetSource) manifestURL(arch, kind, key string) string {
	if s.kind == sourceGitHub {
		return s.root + "/asset-" + kind + "-" + key + "/" + kind + "-" + arch + "-" + key + ".json"
	}
	return s.root + "assets/" + arch + "/" + AssetName(kind, key) + ".json"
}

func (s assetSource) fileURL(arch, kind, key string) string {
	if s.kind == sourceGitHub {
		return s.root + "/asset-" + kind + "-" + key + "/" + kind + "-" + arch + "-" + key + ".zst"
	}
	return s.root + "assets/" + arch + "/" + AssetName(kind, key) + ".zst"
}

// resolveSources lists the asset sources to fetch from, best first:
//
//  1. Options.AssetsURL (explicit /dl/ root configuration),
//  2. the controller an edge node joined (asked afresh only now, when something is missing),
//  3. Options.GitHubReleasesURL (GitHub Releases asset-<kind>-<key>, unless empty/"off"/"none").
//
// Assets are named by key, not by release, so a controller on another version or a shared
// GitHub Release can serve them as long as it has the asset this node's release names.
func (o Options) resolveSources(ctx context.Context) ([]assetSource, error) {
	var out []assetSource
	var seen []string
	add := func(s assetSource) {
		key := fmt.Sprintf("%d:%s", s.kind, s.root)
		if !slices.Contains(seen, key) {
			seen = append(seen, key)
			out = append(out, s)
		}
	}
	if o.AssetsURL != "" {
		u, err := CheckRoot(o.AssetsURL)
		if err != nil {
			return nil, fmt.Errorf("sandbox.firecracker.assets_url: %w", err)
		}
		add(assetSource{kind: sourceDL, root: u})
	}
	if c := o.controller(ctx); c.DownloadURL != "" {
		u, err := CheckRoot(c.DownloadURL)
		switch {
		case err != nil && len(out) == 0 && !githubEnabled(o.GitHubReleasesURL):
			return nil, fmt.Errorf("the controller's download URL is unusable: %w", err)
		case err != nil:
			log(o.Log).Warn("not fetching assets from the controller", "err", err)
		default:
			add(assetSource{kind: sourceDL, root: u})
		}
	}
	if githubEnabled(o.GitHubReleasesURL) {
		u, err := CheckGitHubReleasesURL(o.GitHubReleasesURL)
		if err != nil {
			return nil, fmt.Errorf("sandbox.firecracker.github_releases_url: %w", err)
		}
		add(assetSource{kind: sourceGitHub, root: u})
	}
	if len(out) == 0 {
		return nil, errors.New("no source for the guest kernel and base image: set sandbox.firecracker.assets_url to the /dl/ root " +
			"of a host that serves this architecture's assets, enable sandbox.firecracker.github_releases_url, or place them in the data directory (see the install docs)")
	}
	return out, nil
}

func githubEnabled(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	return s != "" && s != "off" && s != "none"
}

// CheckRoot accepts the /dl/ root of an asset source: an absolute HTTP(S) URL without credentials,
// query or fragment, ending in "/".
func CheckRoot(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("%q must be an absolute HTTP(S) URL without credentials", raw)
	}
	if !strings.HasSuffix(u.Path, "/") {
		return "", fmt.Errorf("%q must be a /dl/ root ending in \"/\"", raw)
	}
	return raw, nil
}

// CheckGitHubReleasesURL accepts a GitHub Releases download base URL (for example
// https://github.com/gempir/agenthold/releases/download): an absolute HTTP(S) URL without
// credentials, query or fragment. Any trailing slash is trimmed.
func CheckGitHubReleasesURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("%q must be an absolute HTTP(S) URL without credentials", raw)
	}
	return raw, nil
}

// controller returns what is known about the node's controller, asking it afresh first when the
// caller provided a way to (only reached when a download is actually needed).
func (o Options) controller(ctx context.Context) Controller {
	c := o.Controller
	if c.Refresh == nil {
		return c
	}
	fresh, err := c.Refresh(ctx)
	if err != nil {
		log(o.Log).Info("could not ask the controller where it serves downloads from; using what was learned before", "err", err)
		return c
	}
	fresh.Live = true
	return fresh
}

func log(l *slog.Logger) *slog.Logger {
	if l == nil {
		return slog.Default()
	}
	return l
}
