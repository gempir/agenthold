package harnessupdate

import (
	"context"
	"crypto/sha512"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	_ "github.com/gempir/agenthold/internal/harness/antigravity"
	_ "github.com/gempir/agenthold/internal/harness/claude"
	_ "github.com/gempir/agenthold/internal/harness/codex"
	_ "github.com/gempir/agenthold/internal/harness/opencode"

	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/store/db"
	"github.com/gempir/agenthold/internal/tunnel"
)

type memStore struct {
	mu   sync.Mutex
	rows map[string]db.HarnessVersion
}

func (m *memStore) ListHarnessVersions(context.Context) ([]db.HarnessVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []db.HarnessVersion
	for _, r := range m.rows {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].HarnessID < out[j].HarnessID })
	return out, nil
}

func (m *memStore) GetHarnessVersion(_ context.Context, id string) (db.HarnessVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	if !ok {
		return r, sql.ErrNoRows
	}
	return r, nil
}

func (m *memStore) UpsertHarnessVersion(_ context.Context, p db.UpsertHarnessVersionParams) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string]db.HarnessVersion{}
	}
	m.rows[p.HarnessID] = db.HarnessVersion(p)
	return nil
}

// channels serves fake npm dist-tags and Antigravity manifests.
type channels struct {
	mu     sync.Mutex
	npm    map[string]string
	agy    string
	agyURL string
	agySHA string
	fail   bool
}

func (c *channels) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.fail {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/npm/") && strings.HasSuffix(r.URL.Path, "/latest"):
			pkg := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/npm/"), "/latest")
			v, ok := c.npm[pkg]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprintf(w, `{"name":%q,"version":%q}`, pkg, v)
		case strings.HasPrefix(r.URL.Path, "/agy/linux_"):
			sha := c.agySHA
			if sha == "" {
				sha = strings.Repeat("ab", 64)
			}
			url := c.agyURL
			if url == "" {
				url = "https://example.invalid/" + r.URL.Path
			}
			_, _ = fmt.Fprintf(w, `{"version":%q,"url":%q,"sha512":%q}`, c.agy, url, sha)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newService(t *testing.T, ch *channels) (*Service, *[]string) {
	srv := ch.server(t)
	var changes []string
	var mu sync.Mutex
	s := &Service{
		Store:        &memStore{},
		NPMRegistry:  srv.URL + "/npm",
		AgyManifests: srv.URL + "/agy",
		Pins:         map[string]string{"claude-code": "2.1.330", "codex": "0.171.0", "opencode": "1.19.5", "antigravity": "1.5.21"},
		OnChange: func(id string) {
			mu.Lock()
			changes = append(changes, id)
			mu.Unlock()
		},
	}
	return s, &changes
}

func state(t *testing.T, s *Service, id string) State {
	t.Helper()
	st, err := s.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0},
		{"1.10.0", "1.9.9", 1},
		{"0.171.0", "0.174.0", -1},
		{"2.0.0-beta.1", "2.0.0", -1},
		{"2.0.0", "2.0.0-beta.1", 1},
		{"", "0.0.1", -1},
		{"1.2", "1.2.0", 0},
		{"1.2.3+build", "1.2.3", 0},
	} {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestCheckAutoUpdates(t *testing.T) {
	ch := &channels{npm: map[string]string{"@anthropic-ai/claude-code": "2.1.337", "@openai/codex": "0.171.0", "opencode-ai": "1.19.6"}, agy: "1.5.25"}
	s, changes := newService(t, ch)
	if err := s.Check(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if st := state(t, s, "claude-code"); st.Version != "2.1.337" || st.FromImage || st.LatestVersion != "2.1.337" || st.UpdateAvailable() || st.CheckedAt.IsZero() {
		t.Errorf("claude-code: %+v", st)
	}
	if st := state(t, s, "codex"); st.Version != "0.171.0" || !st.FromImage {
		t.Errorf("codex (no newer release): %+v", st)
	}
	if st := state(t, s, "antigravity"); st.Version != "1.5.25" {
		t.Errorf("antigravity: %+v", st)
	}
	rel, err := s.target(context.Background(), mustAdapter(t, "antigravity"), "1.5.21")
	if err != nil || rel == nil || rel.Artifacts["arm64"].URL == "" || rel.Artifacts["amd64"].SHA512 == "" {
		t.Errorf("antigravity target %+v, %v", rel, err)
	}
	sort.Strings(*changes)
	if got := strings.Join(*changes, ","); got != "antigravity,claude-code,opencode" {
		t.Errorf("changes %s", got)
	}

	// A second check without new releases changes nothing.
	*changes = nil
	if err := s.Check(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if len(*changes) != 0 {
		t.Errorf("changes %v", *changes)
	}
}

func TestManualUpdateAndImage(t *testing.T) {
	ch := &channels{npm: map[string]string{"@openai/codex": "0.174.0"}}
	s, changes := newService(t, ch)
	ctx := context.Background()
	if _, err := s.SetAutoUpdate(ctx, "codex", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Check(ctx, "codex"); err != nil {
		t.Fatal(err)
	}
	st := state(t, s, "codex")
	if st.Version != "0.171.0" || !st.UpdateAvailable() || st.LatestVersion != "0.174.0" {
		t.Fatalf("auto-update off still selected: %+v", st)
	}
	if len(*changes) != 0 {
		t.Fatalf("changes %v", *changes)
	}
	st, err := s.Update(ctx, "codex")
	if err != nil {
		t.Fatal(err)
	}
	if st.Version != "0.174.0" || st.AutoUpdate || st.UpdateAvailable() {
		t.Errorf("after update: %+v", st)
	}
	if st, err = s.UseImage(ctx, "codex"); err != nil || st.Version != "0.171.0" || !st.FromImage || st.AutoUpdate {
		t.Errorf("use image: %+v %v", st, err)
	}
	if got := strings.Join(*changes, ","); got != "codex,codex" {
		t.Errorf("changes %s", got)
	}
	// Turning auto-update on selects the known latest release.
	if st, err = s.SetAutoUpdate(ctx, "codex", true); err != nil || st.Version != "0.174.0" {
		t.Errorf("auto-update on: %+v %v", st, err)
	}
}

func mustAdapter(t *testing.T, id string) *harness.Adapter {
	t.Helper()
	ad, ok := harness.Get(id)
	if !ok {
		t.Fatal(id)
	}
	return ad
}

// hostGuest runs the guest commands on this machine.
type hostGuest struct{ calls atomic.Int32 }

func (g *hostGuest) Exec(ctx context.Context, argv []string, dir string, env map[string]string, _ int, _ int64) (tunnel.ExecReply, error) {
	g.calls.Add(1)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return tunnel.ExecReply{}, err
	}
	return tunnel.ExecReply{Output: string(out), ExitCode: cmd.ProcessState.ExitCode()}, nil
}

// agyTarball builds a fake Antigravity CLI release.
func agyTarball(t *testing.T, version string) (string, string) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "antigravity"), []byte("#!/bin/sh\necho "+version+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	tgz := filepath.Join(dir, "cli.tar.gz")
	if out, err := exec.Command("tar", "-czf", tgz, "-C", src, "antigravity").CombinedOutput(); err != nil {
		t.Fatalf("tar: %v %s", err, out)
	}
	raw, err := os.ReadFile(tgz)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha512.Sum512(raw)
	return "file://" + tgz, hex.EncodeToString(sum[:])
}

func TestResolveAndInstallBinary(t *testing.T) {
	for _, tool := range []string{"bash", "curl", "tar", "sha512sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	url, sum := agyTarball(t, "1.5.25")
	ch := &channels{agy: "1.5.25", agyURL: url, agySHA: sum}
	s, _ := newService(t, ch)
	s.fileURLs = true
	n := &noter{installing: make(chan sandbox.ID, 8)}
	s.Noter = n
	ctx := context.Background()
	ad := mustAdapter(t, "antigravity")
	home := t.TempDir()
	g := &hostGuest{}

	// The image's version: nothing to install, nothing run in the guest.
	if r := s.Resolve(ctx, ad, g, home); r.Pending || r.Version != "1.5.21" || r.Command[0] != "agy" {
		t.Fatalf("before an update: %+v (%d calls)", r, g.calls.Load())
	}
	if err := s.Check(ctx, "antigravity"); err != nil {
		t.Fatal(err)
	}
	// Selected but not installed: the image's version runs meanwhile.
	r := s.Resolve(ctx, ad, g, home)
	if !r.Pending || r.Version != "1.5.21" || r.Command[0] != "agy" {
		t.Fatalf("pending: %+v", r)
	}
	v, err := s.Install(ctx, "agent", ad, g, home)
	if err != nil || v != "1.5.25" {
		t.Fatalf("install: %q %v", v, err)
	}
	if id := <-n.installing; id != "agent" {
		t.Errorf("told of an installation in %q", id)
	}
	r = s.Resolve(ctx, ad, g, home)
	bin := filepath.Join(home, Subdir, "antigravity", "1.5.25", "antigravity")
	if r.Pending || r.Version != "1.5.25" || r.Command[0] != bin || strings.Join(r.Command[1:], " ") != strings.Join(ad.Command[1:], " ") {
		t.Fatalf("installed: %+v", r)
	}
	// Installing again is a no-op.
	if v, err := s.Install(ctx, "agent", ad, g, home); err != nil || v != "1.5.25" {
		t.Fatalf("reinstall: %q %v", v, err)
	}

	// A newer release: the installed one runs until the new one is there,
	// and the one before stays (a running process may use it).
	url2, sum2 := agyTarball(t, "1.6.0")
	ch.mu.Lock()
	ch.agy, ch.agyURL, ch.agySHA = "1.6.0", url2, sum2
	ch.mu.Unlock()
	if err := s.Check(ctx, "antigravity"); err != nil {
		t.Fatal(err)
	}
	if r := s.Resolve(ctx, ad, g, home); !r.Pending || r.Version != "1.5.25" || r.Command[0] != bin {
		t.Fatalf("fallback: %+v", r)
	}
	if _, err := s.Install(ctx, "agent", ad, g, home); err != nil {
		t.Fatal(err)
	}
	if r := s.Resolve(ctx, ad, g, home); r.Pending || r.Version != "1.6.0" {
		t.Fatalf("after second install: %+v", r)
	}
	if _, err := os.Stat(bin); err != nil {
		t.Errorf("the previous version was removed: %v", err)
	}

	// A third release removes the oldest.
	url3, sum3 := agyTarball(t, "1.7.0")
	ch.mu.Lock()
	ch.agy, ch.agyURL, ch.agySHA = "1.7.0", url3, sum3
	ch.mu.Unlock()
	if err := s.Check(ctx, "antigravity"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Install(ctx, "agent", ad, g, home); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		t.Errorf("the oldest version was kept: %v", err)
	}

	// A bad checksum fails and installs nothing.
	ch.mu.Lock()
	ch.agy, ch.agySHA = "1.8.0", strings.Repeat("00", 64)
	ch.mu.Unlock()
	if err := s.Check(ctx, "antigravity"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Install(ctx, "agent", ad, g, home); err == nil {
		t.Fatal("installed a download with a wrong checksum")
	}
	if _, err := os.Stat(filepath.Join(home, Subdir, "antigravity", "1.8.0")); !os.IsNotExist(err) {
		t.Errorf("a failed install left files: %v", err)
	}

	// Back to the image's version.
	if _, err := s.UseImage(ctx, "antigravity"); err != nil {
		t.Fatal(err)
	}
	if r := s.Resolve(ctx, ad, g, home); r.Pending || r.Command[0] != "agy" {
		t.Fatalf("image again: %+v", r)
	}
}

// layerGuest answers the layer probe like a sandbox whose harnesses layer pins
// the given npm versions, and refuses everything else.
type layerGuest struct{ deps map[string]string }

func (g layerGuest) Exec(_ context.Context, argv []string, _ string, _ map[string]string, _ int, _ int64) (tunnel.ExecReply, error) {
	if len(argv) == 3 && argv[2] == layerInfoScript {
		raw, _ := json.Marshal(map[string]any{"dependencies": g.deps})
		return tunnel.ExecReply{Output: string(raw) + "\n---\n"}, nil
	}
	return tunnel.ExecReply{Output: "none", ExitCode: 0}, nil
}

// A sandbox whose layer is older than the server's own pin (it kept running
// across an upgrade, or its node is behind) must still get the selected version.
func TestStaleLayerGetsTheSelectedVersion(t *testing.T) {
	ch := &channels{npm: map[string]string{"@anthropic-ai/claude-code": "2.1.355"}}
	s, _ := newService(t, ch)
	s.Pins["claude-code"] = "2.1.355" // this server was built with the new pin
	ctx := context.Background()
	if err := s.Check(ctx, "claude-code"); err != nil {
		t.Fatal(err)
	}
	ad := mustAdapter(t, "claude-code")

	stale := layerGuest{deps: map[string]string{"@anthropic-ai/claude-code": "2.1.330"}}
	if r := s.Resolve(ctx, ad, stale, t.TempDir()); !r.Pending || r.Version != "2.1.330" {
		t.Errorf("stale layer: %+v, want pending on 2.1.330", r)
	}
	current := layerGuest{deps: map[string]string{"@anthropic-ai/claude-code": "2.1.355"}}
	if r := s.Resolve(ctx, ad, current, t.TempDir()); r.Pending || r.Version != "2.1.355" {
		t.Errorf("current layer: %+v, want 2.1.355 and nothing pending", r)
	}
}

const filefragList = `Filesystem type is: ef53
File size of /home/agent/x is 312354336 (76259 blocks of 4096 bytes)
 ext:     logical_offset:        physical_offset: length:   expected: flags:
   0:        0..   16383:      49152..     65535:  16384:            
   1:    16384..   76258:     133120..    137698:   4579:     124928: last,eof
/home/agent/x: 2 extents found
`

// pagesGuest answers pagesScript only.
type pagesGuest struct {
	out  string
	argv []string
}

func (g *pagesGuest) Exec(_ context.Context, argv []string, _ string, _ map[string]string, _ int, _ int64) (tunnel.ExecReply, error) {
	g.argv = argv
	return tunnel.ExecReply{Output: g.out}, nil
}

type noter struct {
	installing chan sandbox.ID
	mu         sync.Mutex
	pages      []sandbox.HarnessPages
}

func (n *noter) HarnessInstalling(_ context.Context, id sandbox.ID) error {
	n.installing <- id
	return errors.New("must not matter")
}

func (n *noter) HarnessInstalled(_ context.Context, _ sandbox.ID, p sandbox.HarnessPages) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.pages = append(n.pages, p)
	return nil
}

func TestReportPages(t *testing.T) {
	n := &noter{}
	s := &Service{Noter: n}
	report := func(out string) (*pagesGuest, error) {
		g := &pagesGuest{out: out}
		return g, s.reportPages(t.Context(), "agent", mustAdapter(t, "codex"), g, "/home/agent", "2.0.0")
	}
	g, err := report("new\n" + filefragList + "old\n" + strings.ReplaceAll(filefragList, "49152", "    1") + "layer\nend\n")
	if err != nil {
		t.Fatal(err)
	}
	want := sandbox.HarnessPages{New: [][2]int64{{49152, 65536}, {133120, 137699}}, Old: [][2]int64{{1, 65536}, {133120, 137699}}}
	if len(n.pages) != 1 || !reflect.DeepEqual(n.pages[0], want) {
		t.Errorf("reported %+v, want %+v", n.pages, want)
	}
	if a := g.argv[4:]; !slices.Equal(a, []string{"/home/agent/.agenthold/harnesses/codex", "2.0.0", "/opt/agenthold/tools/node_modules/@openai/codex*"}) {
		t.Errorf("asked about %q", a)
	}

	// A list that was cut off or has blocks without a place is not used, and a
	// harness without a large program has none.
	if _, err := report("end\n"); err != nil {
		t.Error(err)
	}
	for _, out := range []string{"", "new\n" + filefragList, "new\n" + strings.ReplaceAll(filefragList, "last,eof", "last,unknown_loc,delalloc,eof") + "end\n"} {
		if _, err := report(out); err == nil {
			t.Errorf("no error for %q", out)
		}
	}
	if len(n.pages) != 5 {
		t.Errorf("%d reports, want 5", len(n.pages))
	}
	for _, p := range n.pages[1:] {
		if !reflect.DeepEqual(p, sandbox.HarnessPages{}) {
			t.Errorf("reported %+v", p)
		}
	}
}
