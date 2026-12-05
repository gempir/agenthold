package harnessupdate

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gempir/agenthold/images"
	"github.com/gempir/agenthold/internal/harness"
)

// agyBinary is the versions.env prefix of the Antigravity CLI.
const agyBinary = "AGY"

var (
	versionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.+-]+)?$`)
	sha512Pattern  = regexp.MustCompile(`^[0-9a-f]{128}$`)
)

// ImagePins returns the harness versions of the harnesses layer the binary
// was built with, by harness id.
func ImagePins() (map[string]string, error) {
	var pkg struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(images.HarnessPackages, &pkg); err != nil {
		return nil, fmt.Errorf("images/harnesses/package.json: %w", err)
	}
	env := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(images.HarnessVersions))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if k, v, ok := strings.Cut(line, "="); ok && !strings.HasPrefix(line, "#") {
			env[k] = v
		}
	}
	out := map[string]string{}
	for _, ad := range managed() {
		switch {
		case ad.Package != "":
			out[ad.ID] = pkg.Dependencies[ad.Package]
		case ad.Binary != "":
			out[ad.ID] = env[ad.Binary+"_VERSION"]
		}
	}
	return out, nil
}

// latest fetches the newest release of ad.
func (s *Service) latest(ctx context.Context, ad *harness.Adapter) (Release, error) {
	switch {
	case ad.Package != "":
		base := s.NPMRegistry
		if base == "" {
			base = DefaultNPMRegistry
		}
		var doc struct {
			Version string `json:"version"`
		}
		if err := s.getJSON(ctx, strings.TrimRight(base, "/")+"/"+ad.Package+"/latest", &doc); err != nil {
			return Release{}, err
		}
		if !versionPattern.MatchString(doc.Version) {
			return Release{}, fmt.Errorf("the npm registry reported an invalid version %q", doc.Version)
		}
		return Release{Version: doc.Version}, nil
	case ad.Binary == agyBinary:
		base := s.AgyManifests
		if base == "" {
			base = DefaultAgyManifests
		}
		rel := Release{Artifacts: map[string]Artifact{}}
		for _, arch := range []string{"arm64", "amd64"} {
			var m struct {
				Version string `json:"version"`
				URL     string `json:"url"`
				SHA512  string `json:"sha512"`
			}
			if err := s.getJSON(ctx, strings.TrimRight(base, "/")+"/linux_"+arch+".json", &m); err != nil {
				return Release{}, err
			}
			if !versionPattern.MatchString(m.Version) || !s.downloadable(m.URL) || !sha512Pattern.MatchString(m.SHA512) {
				return Release{}, fmt.Errorf("the %s updater manifest is invalid", arch)
			}
			if rel.Version != "" && rel.Version != m.Version {
				return Release{}, fmt.Errorf("the updater manifests disagree (%s and %s)", rel.Version, m.Version)
			}
			rel.Version = m.Version
			rel.Artifacts[arch] = Artifact{URL: m.URL, SHA512: m.SHA512}
		}
		return rel, nil
	}
	return Release{}, fmt.Errorf("%s has no release channel", ad.Name)
}

func (s *Service) getJSON(ctx context.Context, url string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.client().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(v)
}

// Compare compares two dotted versions numerically ("1.10.0" > "1.9.3"); a
// pre-release ("1.2.0-beta") sorts before its release. An empty version is
// the oldest.
func Compare(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return -1
	}
	if b == "" {
		return 1
	}
	ac, apre, _ := strings.Cut(strings.SplitN(a, "+", 2)[0], "-")
	bc, bpre, _ := strings.Cut(strings.SplitN(b, "+", 2)[0], "-")
	as, bs := strings.Split(ac, "."), strings.Split(bc, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	switch {
	case apre == bpre:
		return 0
	case apre == "":
		return 1
	case bpre == "":
		return -1
	}
	return strings.Compare(apre, bpre)
}

// downloadable reports whether url is an accepted download location.
func (s *Service) downloadable(url string) bool {
	return strings.HasPrefix(url, "https://") || (s.fileURLs && strings.HasPrefix(url, "file://"))
}
