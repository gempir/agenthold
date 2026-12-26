package sandboxd_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/sandboxd"
	"github.com/gempir/agenthold/internal/tunnel"
)

func setup(t *testing.T, onShutdown ...func()) (*tunnel.Session, string) {
	t.Helper()
	var shutdown func()
	if len(onShutdown) > 0 {
		shutdown = onShutdown[0]
	}
	return setupWith(t, func(c *sandboxd.Config) { c.OnShutdown = shutdown })
}

// setupWith starts a daemon whose configuration configure may change.
func setupWith(t *testing.T, configure func(*sandboxd.Config)) (*tunnel.Session, string) {
	t.Helper()
	hub := tunnel.NewHub(func(_ context.Context, agentID, token string) error {
		if agentID != "ag_1" || token != "secret" {
			return errors.New("bad token")
		}
		return nil
	}, nil)
	srv := httptest.NewServer(hub)
	t.Cleanup(srv.Close)

	home := t.TempDir()
	cfg := sandboxd.Config{
		Boot: sandboxd.Boot{AgentID: "ag_1", Token: "secret", TunnelURL: "ws" + strings.TrimPrefix(srv.URL, "http")},
		Home: home, Version: "test",
	}
	if configure != nil {
		configure(&cfg)
	}
	d, err := sandboxd.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = d.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	wctx, wcancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer wcancel()
	s, err := hub.Wait(wctx, "ag_1")
	if err != nil {
		t.Fatal(err)
	}
	if s.Hello.Version != "test" || s.Hello.Home != home {
		t.Fatalf("hello = %+v", s.Hello)
	}
	return s, home
}

func TestFiles(t *testing.T) {
	t.Parallel()
	s, home := setup(t)
	ctx := t.Context()
	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	big := bytes.Repeat([]byte("0123456789"), 300_000) // 3 MB: several frames
	if err := s.WriteFile(ctx, "projects/a/big.bin", 0o600, bytes.NewReader(big)); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(home, "projects/a/big.bin")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("stat: %v %v", fi, err)
	}
	var out bytes.Buffer
	var size int64
	if err := s.ReadFile(ctx, "~/projects/a/big.bin", func(n int64) { size = n }, &out); err != nil {
		t.Fatal(err)
	}
	if size != int64(len(big)) || !bytes.Equal(out.Bytes(), big) {
		t.Fatalf("read back %d bytes (size %d)", out.Len(), size)
	}
	if err := s.Mkdir(ctx, "projects/b", false); err != nil {
		t.Fatal(err)
	}
	ls, err := s.List(ctx, "projects")
	if err != nil {
		t.Fatal(err)
	}
	if ls.Path != filepath.Join(home, "projects") || len(ls.Entries) != 2 || !ls.Entries[0].IsDir || ls.Entries[0].Name != "a" {
		t.Fatalf("list = %+v", ls)
	}
	var rerr *tunnel.RemoteError
	if err := s.ReadFile(ctx, "missing.txt", nil, &out); !errors.As(err, &rerr) {
		t.Fatalf("missing file err = %v", err)
	}
	if err := s.Remove(ctx, "projects", false); err == nil {
		t.Fatal("non-recursive remove of a non-empty dir succeeded")
	}
	if err := s.Remove(ctx, "projects", true); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(ctx, "~", true); err == nil {
		t.Fatal("removing home succeeded")
	}
}

func TestPTY(t *testing.T) {
	t.Parallel()
	s, home := setup(t)
	term, err := s.PTY(t.Context(), tunnel.Open{
		Cmd:  []string{"/bin/sh", "-c", `stty size; pwd; read line; echo "got:$line"; exit 3`},
		Cols: 120, Rows: 40,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	if _, err := term.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, err := term.ReadOutput(&out)
	if err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"40 120", home, "got:hello"} {
		if !strings.Contains(got, want) {
			t.Errorf("output %q does not contain %q", got, want)
		}
	}
	if code != 3 {
		t.Fatalf("exit code = %d", code)
	}
}

func TestReconnectsAfterDrop(t *testing.T) {
	t.Parallel()
	s, _ := setup(t)
	hub := s.Hub()
	hub.Disconnect("ag_1")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		s2, err := hub.Wait(ctx, "ag_1")
		if err != nil {
			t.Fatal(err)
		}
		if s2 != s {
			if err := s2.Ping(ctx); err != nil {
				t.Fatal(err)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A listing larger than one frame (about 9,000 files).
func TestListLargeDirectory(t *testing.T) {
	t.Parallel()
	s, home := setup(t)
	dir := filepath.Join(home, "big")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const n = 6000
	for i := range n {
		if err := os.Symlink(strings.Repeat("t", 100), filepath.Join(dir, fmt.Sprintf("%0100d", i))); err != nil {
			t.Fatal(err)
		}
	}
	ls, err := s.List(t.Context(), "big")
	if err != nil || len(ls.Entries) != n || ls.Entries[n-1].Name != fmt.Sprintf("%0100d", n-1) {
		t.Fatalf("%d entries, err = %v", len(ls.Entries), err)
	}
}

// The resume listener sits in a blocking accept, so it must not hold up a
// stop: init would wait out its grace, then kill the services' supervisor
// after it had started them again.
func TestRunEndsPromptly(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	d, err := sandboxd.New(sandboxd.Config{
		Boot: sandboxd.Boot{AgentID: "ag_1", Token: "secret", TunnelURL: "ws://127.0.0.1:1"}, // the tunnel is down
		Home: home, ResumePort: sandboxd.ResumePort,
		Services: []tunnel.ServiceSpec{{Name: "web", Command: "trap 'echo clean > ended; exit 0' TERM; echo > up; while :; do sleep 0.05; done", Enabled: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	listening, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	d.SetResumeListener(func(context.Context, uint32) { close(listening); <-release })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { _ = d.Run(ctx); close(done) }()
	<-listening
	waitFor(t, "the service", func() bool { _, err := os.Stat(filepath.Join(home, "up")); return err == nil })
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run waits for the resume listener")
	}
	if b, err := os.ReadFile(filepath.Join(home, "ended")); err != nil || string(b) != "clean\n" {
		t.Fatalf("service was not stopped cleanly: %q %v", b, err)
	}
}
