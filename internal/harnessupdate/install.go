package harnessupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/tunnel"
)

// Subdir holds the installed harness versions under the agent's home:
// <Subdir>/<harness>/<version>/ (its executable's path in "command"), and
// <Subdir>/<harness>/current naming the version installed last.
const Subdir = ".agenthold/harnesses"

// SharedDir is where the node-shared read-only harness updates layer
// (sys_harness_updates) installs updated harness versions inside the guest:
// <SharedDir>/<harness>/<version>/command. Every VM on the node shares one
// host page cache copy of these binaries instead of duplicating 1-2 GiB into
// each agent's private home.ext4.
const SharedDir = "/opt/agenthold/harnesses"

// ManagedImageID is the reserved images.id used to build and distribute the
// shared read-only harness updates layer across nodes.
const ManagedImageID = "sys_harness_updates"

const installTimeout = 900 // seconds

// Guest runs commands in a sandbox (a *tunnel.Session).
type Guest interface {
	Exec(ctx context.Context, argv []string, dir string, env map[string]string, timeoutSec int, maxBytes int64) (tunnel.ExecReply, error)
}

// Resolved is how a new process of a harness starts in one sandbox.
type Resolved struct {
	Command []string
	// Version is the version Command runs ("" when unknown).
	Version string
	// Pending: the selected version is not installed in the sandbox yet
	// (Command runs an older one); Install installs it.
	Pending bool
}

func harnessDir(home string, ad *harness.Adapter) string {
	if home == "" {
		home = "/home/agent"
	}
	return path.Join(home, Subdir, ad.ID)
}

func sharedHarnessDir(ad *harness.Adapter) string {
	return path.Join(SharedDir, ad.ID)
}

const resolveScript = `D="$1"; V="$2"; S="$3"
cmd_of() { [ -f "$1/$2/command" ] && x="$(cat "$1/$2/command")" && [ -x "$x" ] && printf '%s' "$x"; }
if [ -n "$S" ] && x="$(cmd_of "$S" "$V")"; then
  # Shared read-only layer already provides the target version: prune stale
  # private copies under ~/.agenthold/harnesses to reclaim home.ext4 space.
  if [ -d "$D" ]; then
    rm -rf "$D" 2>/dev/null || true
  fi
  printf 'shared %s %s' "$V" "$x"
  exit 0
fi
if x="$(cmd_of "$D" "$V")"; then printf 'ok %s %s' "$V" "$x"; exit 0; fi
if [ -n "$S" ]; then
  sc="$(cat "$S/current" 2>/dev/null || true)"
  if [ -n "$sc" ] && x="$(cmd_of "$S" "$sc")"; then printf 'fallback %s %s' "$sc" "$x"; exit 0; fi
fi
c="$(cat "$D/current" 2>/dev/null || true)"
if [ -n "$c" ] && x="$(cmd_of "$D" "$c")"; then printf 'fallback %s %s' "$c" "$x"; exit 0; fi
printf none
`

// layerInfoScript prints the harnesses layer's package.json, a line "---" and
// the names of the pinned native harness builds the layer carries.
const layerInfoScript = `cat /opt/agenthold/tools/package.json 2>/dev/null; printf '\n---\n'; ls /opt/agenthold/antigravity-cli 2>/dev/null`

// guestImageVersion is the version of ad that the sandbox's harnesses layer
// really carries. The layer is attached when the sandbox boots and can be older
// than the one this server was built with (a sandbox that kept running, a node
// that has not updated), so the server's own pin cannot stand in for it: with
// it, a stale layer would look current and never get the selected version.
// It falls back to the server's pin when the sandbox cannot tell.
func (s *Service) guestImageVersion(ctx context.Context, ad *harness.Adapter, g Guest) string {
	pin := s.ImageVersion(ad)
	if g == nil {
		return pin
	}
	res, err := g.Exec(ctx, []string{"bash", "-c", layerInfoScript}, "", nil, 15, 16*1024)
	if err != nil || res.ExitCode != 0 {
		return pin
	}
	pkgJSON, native, _ := strings.Cut(res.Output, "\n---\n")
	switch {
	case ad.Package != "":
		var pkg struct {
			Dependencies map[string]string `json:"dependencies"`
		}
		if json.Unmarshal([]byte(pkgJSON), &pkg) == nil && pkg.Dependencies[ad.Package] != "" {
			return pkg.Dependencies[ad.Package]
		}
	case ad.Binary == agyBinary:
		// One directory per version: the layer ships exactly one.
		if f := strings.Fields(native); len(f) == 1 {
			return f[0]
		}
	}
	return pin
}

// Resolve picks the command a new process of ad runs in the sandbox: the
// selected version when it is installed there, else the newest one installed
// before, else the image's.
func (s *Service) Resolve(ctx context.Context, ad *harness.Adapter, g Guest, home string) Resolved {
	image := Resolved{Command: ad.Command, Version: s.guestImageVersion(ctx, ad, g)}
	target, err := s.target(ctx, ad, image.Version)
	if err != nil {
		s.log().Warn("harness versions: cannot read the selected version", "harness", ad.ID, "err", err)
		return image
	}
	if target == nil || len(ad.Command) == 0 {
		return image
	}
	image.Pending = true
	res, err := g.Exec(ctx, []string{"bash", "-c", resolveScript, "_", harnessDir(home, ad), target.Version, sharedHarnessDir(ad)}, "", nil, 30, 8192)
	if err != nil || res.ExitCode != 0 {
		return image
	}
	kind, rest, _ := strings.Cut(strings.TrimSpace(res.Output), " ")
	version, bin, _ := strings.Cut(rest, " ")
	inHome := strings.HasPrefix(bin, harnessDir(home, ad)+"/")
	inShared := strings.HasPrefix(bin, sharedHarnessDir(ad)+"/")
	if bin == "" || (!inHome && !inShared) {
		return image
	}
	cmd := append([]string{bin}, ad.Command[1:]...)
	switch {
	case kind == "shared" || kind == "ok":
		return Resolved{Command: cmd, Version: version}
	case kind == "fallback" && Compare(version, image.Version) > 0:
		return Resolved{Command: cmd, Version: version, Pending: true}
	}
	return image
}

// BuildSharedLayerScript returns a deterministic shell script that installs
// every managed harness whose selected version is newer than the base image's
// pin into SharedDir (/opt/agenthold/harnesses/<id>/<version>/). Returns ""
// when all managed harnesses use their image-pinned versions.
func (s *Service) BuildSharedLayerScript(ctx context.Context) (string, error) {
	var parts []string
	parts = append(parts, "set -euo pipefail", "umask 022", "mkdir -p "+SharedDir)
	count := 0
	for _, ad := range managed() {
		if !updatable(ad) {
			continue
		}
		rel, err := s.target(ctx, ad, s.ImageVersion(ad))
		if err != nil {
			return "", err
		}
		if rel == nil || len(ad.Command) == 0 {
			continue
		}
		dir := sharedHarnessDir(ad)
		ver := rel.Version
		switch {
		case ad.Package != "":
			count++
			parts = append(parts, fmt.Sprintf(`(
  D=%q; V=%q; SPEC=%q; CMD=%q
  mkdir -p "$D/$V"
  cd "$D/$V"
  printf '{"name":"agenthold-harness","private":true}\n' >package.json
  bun add --exact --trust "$SPEC"
  printf '%%s' "$D/$V/node_modules/.bin/$CMD" >"$D/$V/command"
  printf '%%s' "$V" >"$D/current"
)`, dir, ver, ad.Package+"@"+ver, ad.Command[0]))
		case ad.Binary == agyBinary:
			arm := rel.Artifacts["arm64"]
			amd := rel.Artifacts["amd64"]
			if arm.URL == "" && amd.URL == "" {
				continue
			}
			count++
			parts = append(parts, fmt.Sprintf(`(
  D=%q; V=%q
  case "$(uname -m)" in
    aarch64|arm64) URL=%q; SHA=%q ;;
    x86_64|amd64) URL=%q; SHA=%q ;;
    *) exit 0 ;;
  esac
  [ -n "$URL" ] || exit 0
  mkdir -p "$D/$V"
  TMP="$(mktemp -d)"
  trap 'rm -rf "$TMP"' EXIT
  curl -fsSL --retry 3 --max-time 600 -o "$TMP/dl.tar.gz" "$URL"
  echo "$SHA  $TMP/dl.tar.gz" | sha512sum -c --quiet -
  tar -xzf "$TMP/dl.tar.gz" -C "$D/$V" --no-same-owner antigravity
  chmod 0755 "$D/$V/antigravity"
  printf '%%s' "$D/$V/antigravity" >"$D/$V/command"
  printf '%%s' "$V" >"$D/current"
)`, dir, ver, arm.URL, arm.SHA512, amd.URL, amd.SHA512))
		}
	}
	if count == 0 {
		return "", nil
	}
	return strings.Join(parts, "\n") + "\n", nil
}

// Install installs the selected version of ad into the sandbox (nothing when
// it is the image's or already installed) and returns that version. Calls
// with the same key (the agent) and version share one installation.
func (s *Service) Install(ctx context.Context, key string, ad *harness.Adapter, g Guest, home string) (string, error) {
	imageVersion := s.guestImageVersion(ctx, ad, g)
	target, err := s.target(ctx, ad, imageVersion)
	if err != nil {
		return "", err
	}
	if target == nil {
		return imageVersion, nil
	}
	flight := key + "\x00" + ad.ID + "\x00" + target.Version
	for {
		s.mu.Lock()
		if s.installing == nil {
			s.installing = map[string]chan struct{}{}
		}
		wait, busy := s.installing[flight]
		if !busy {
			done := make(chan struct{})
			s.installing[flight] = done
			s.mu.Unlock()
			defer func() {
				s.mu.Lock()
				delete(s.installing, flight)
				s.mu.Unlock()
				close(done)
			}()
			break
		}
		s.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if s.Noter != nil {
		nctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if err := s.Noter.HarnessInstalling(nctx, sandbox.ID(key)); err != nil {
			s.log().Debug("harness versions: the last wake is not noted", "agent", key, "err", err)
		}
		cancel()
	}
	if err := s.install(ctx, ad, g, home, target); err != nil {
		return "", err
	}
	if s.Noter != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			if err := s.reportPages(ctx, key, ad, g, home, target.Version); err != nil {
				s.log().Debug("harness versions: the next wake does not read the new version ahead", "agent", key, "harness", ad.ID, "err", err)
			}
		}()
	}
	return target.Version, nil
}

// pagesScript prints where on its disk the program of each version of a harness
// is, the largest executable in its directory: a line with "new", "old" or
// "layer" (the image's version), then filefrag's list. "end" shows that nothing
// is missing.
const pagesScript = `D="$1"; V="$2"; LAYER="$3" # a pattern
program() { find "$@" -type f -perm -u+x -size +16M -printf '%s %p\n' 2>/dev/null | sort -rn | head -n1 | cut -d' ' -f2-; }
pages() { [ -z "$2" ] || { echo "$1"; /usr/sbin/filefrag -s -v -b4096 "$2" || exit 1; }; }
pages new "$(program "$D/$V")"
for x in "$D"/*/; do [ "$x" = "$D/$V/" ] || pages old "$(program "$x")"; done
pages layer "$(program $LAYER)"
echo end
`

// layerDirs is where the harnesses layer has ad, as a shell pattern.
func layerDirs(ad *harness.Adapter) string {
	if ad.Package != "" {
		return "/opt/agenthold/tools/node_modules/" + ad.Package + "*"
	}
	return "/opt/agenthold/antigravity-cli"
}

// reportPages tells s.Noter where the program of version is on the disk, or that
// it is not known (no pages).
func (s *Service) reportPages(ctx context.Context, key string, ad *harness.Adapter, g Guest, home, version string) error {
	pages, err := programPages(ctx, ad, g, home, version)
	return errors.Join(err, s.Noter.HarnessInstalled(ctx, sandbox.ID(key), pages))
}

func programPages(ctx context.Context, ad *harness.Adapter, g Guest, home, version string) (sandbox.HarnessPages, error) {
	res, err := g.Exec(ctx, []string{"bash", "-c", pagesScript, "_", harnessDir(home, ad), version, layerDirs(ad)}, "", nil, 60, 1<<20)
	if err != nil {
		return sandbox.HarnessPages{}, err
	}
	if res.ExitCode != 0 {
		return sandbox.HarnessPages{}, fmt.Errorf("exit %d: %s", res.ExitCode, tail(res.Output, 200))
	}
	return parsePages(res.Output)
}

// extent is a line of filefrag's list: the first and the last block in the file,
// the same on the disk, the length, and flags.
var extent = regexp.MustCompile(`^\s*\d+:\s*\d+\.\.\s*\d+:\s*(\d+)\.\.\s*(\d+):\s*\d+:(.*)$`)

// parsePages reads what pagesScript prints.
func parsePages(out string) (sandbox.HarnessPages, error) {
	var p sandbox.HarnessPages
	var to *[][2]int64
	end := false
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		switch line {
		case "new":
			to = &p.New
		case "old":
			to = &p.Old
		case "layer":
			to = &p.OldLayer
		case "end":
			end = true
		}
		m := extent.FindStringSubmatch(line)
		if m == nil || to == nil {
			continue
		}
		if strings.Contains(m[3], "unknown") || strings.Contains(m[3], "delalloc") || strings.Contains(m[3], "inline") {
			return sandbox.HarnessPages{}, fmt.Errorf("not in blocks of the disk: %q", line)
		}
		first, err1 := strconv.ParseInt(m[1], 10, 64)
		last, err2 := strconv.ParseInt(m[2], 10, 64)
		if err := errors.Join(err1, err2); err != nil {
			return sandbox.HarnessPages{}, err
		}
		*to = append(*to, [2]int64{first, last + 1})
	}
	if !end {
		return sandbox.HarnessPages{}, errors.New("the list of the program's pages is incomplete")
	}
	return p, nil
}

const finishScript = `
printf '%s' "$X" >"$D/$V/command"
P="$(cat "$D/current" 2>/dev/null || true)"
printf '%s' "$V" >"$D/.current.tmp" && mv -f "$D/.current.tmp" "$D/current"
# Keep this version and the one before (a running process may still use it).
for x in "$D"/*/; do
  n="$(basename "$x")"
  [ "$n" = "$V" ] || [ "$n" = "$P" ] || rm -rf "$x"
done
printf '%s' "$X"
`

const prepareScript = `set -euo pipefail
D="$1"; V="$2"
mkdir -p "$D"
if [ -f "$D/$V/command" ] && [ -x "$(cat "$D/$V/command")" ]; then cat "$D/$V/command"; exit 0; fi
STAGE="$(mktemp -d "$D/.stage.XXXXXX")"
trap 'rm -rf "$STAGE"' EXIT
smoke() { local h; h="$(mktemp -d)"; HOME="$h" "$1" --version >&2 || { rm -rf "$h"; return 1; }; rm -rf "$h"; }
`

const npmScript = prepareScript + `SPEC="$3"; CMD="$4"
cd "$STAGE"
printf '{"name":"agenthold-harness","private":true}\n' >package.json
if command -v bun >/dev/null 2>&1; then
  bun add --exact --trust "$SPEC" >&2
else
  npm install --omit=dev --no-fund --no-audit --no-update-notifier "$SPEC" >&2
fi
cd "$D"
rm -rf "${D:?}/$V"
mv "$STAGE" "$D/$V"
X="$D/$V/node_modules/.bin/$CMD"
smoke "$X" || { rm -rf "${D:?}/$V"; exit 1; }
` + finishScript

const binaryScript = prepareScript + `URL="$3"; SHA="$4"; NAME="$5"
curl -fsSL --retry 3 --max-time 600 -o "$STAGE/download.tar.gz" "$URL"
echo "$SHA  $STAGE/download.tar.gz" | sha512sum -c --quiet -
mkdir "$STAGE/out"
tar -xzf "$STAGE/download.tar.gz" -C "$STAGE/out" --no-same-owner "$NAME"
chmod 0755 "$STAGE/out/$NAME"
rm -rf "${D:?}/$V"
mv "$STAGE/out" "$D/$V"
X="$D/$V/$NAME"
smoke "$X" || { rm -rf "${D:?}/$V"; exit 1; }
` + finishScript

func (s *Service) install(ctx context.Context, ad *harness.Adapter, g Guest, home string, rel *Release) error {
	dir := harnessDir(home, ad)
	var argv []string
	switch {
	case ad.Package != "":
		argv = []string{"bash", "-c", npmScript, "_", dir, rel.Version, ad.Package + "@" + rel.Version, ad.Command[0]}
	case ad.Binary == agyBinary:
		res, err := g.Exec(ctx, []string{"uname", "-m"}, "", nil, 15, 256)
		if err != nil {
			return fmt.Errorf("detect the sandbox's architecture: %w", err)
		}
		arch := map[string]string{"aarch64": "arm64", "arm64": "arm64", "x86_64": "amd64", "amd64": "amd64"}[strings.TrimSpace(res.Output)]
		art, ok := rel.Artifacts[arch]
		if !ok {
			return fmt.Errorf("%s %s has no download for %q", ad.Name, rel.Version, strings.TrimSpace(res.Output))
		}
		argv = []string{"bash", "-c", binaryScript, "_", dir, rel.Version, art.URL, art.SHA512, "antigravity"}
	default:
		return fmt.Errorf("%s has no release channel", ad.Name)
	}
	s.log().Info("harness versions: installing", "harness", ad.ID, "version", rel.Version)
	res, err := g.Exec(ctx, argv, "", nil, installTimeout, 64*1024)
	if err != nil {
		return fmt.Errorf("install %s %s: %w", ad.Name, rel.Version, err)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("install %s %s (exit %d): %s", ad.Name, rel.Version, res.ExitCode, tail(res.Output, 600))
	}
	return nil
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
