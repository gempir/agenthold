package session

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/harnessupdate"
	"github.com/gempir/agenthold/internal/tunnel"
)

type fakeVersions struct {
	mu        sync.Mutex
	installed chan string
	version   string
}

func (f *fakeVersions) Resolve(_ context.Context, ad *harness.Adapter, _ harnessupdate.Guest, _ string) harnessupdate.Resolved {
	return harnessupdate.Resolved{Command: ad.Command, Version: "1.0.0", Pending: true}
}

func (f *fakeVersions) Install(_ context.Context, key string, _ *harness.Adapter, _ harnessupdate.Guest, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	defer func() { f.installed <- key }()
	return f.version, nil
}

func TestHarnessVersionChangedRetiresOutdatedProcesses(t *testing.T) {
	t.Parallel()
	m := NewManager(nil, nil, nil)
	defer m.cancel()
	fv := &fakeVersions{installed: make(chan string, 4), version: "2.0.0"}
	m.SetHarnessVersions(fv)
	ad := &harness.Adapter{ID: "h", Name: "H", Package: "h", Command: []string{"h"}}
	other := &harness.Adapter{ID: "o", Name: "O", Package: "o", Command: []string{"o"}}
	outdated := newHarnessConn(m, "a1", ad, nil)
	outdated.version = "1.0.0"
	current := newHarnessConn(m, "a2", ad, nil)
	current.version = "2.0.0"
	unrelated := newHarnessConn(m, "a1", other, nil)
	unrelated.version = "1.0.0"
	m.conns[connKey{agentID: "a1", harness: "h"}] = outdated
	m.conns[connKey{agentID: "a2", harness: "h"}] = current
	m.conns[connKey{agentID: "a1", harness: "o"}] = unrelated

	m.HarnessVersionChanged("h")
	got := map[string]bool{<-fv.installed: true, <-fv.installed: true}
	if !got["a1"] || !got["a2"] {
		t.Fatalf("installed for %v", got)
	}
	// installHarness marks after Install returns; wait for the marks.
	waitFor(t, "the outdated harness to be retired", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return outdated.stale
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	if current.stale || unrelated.stale {
		t.Errorf("current stale %v, unrelated stale %v", current.stale, unrelated.stale)
	}
	if !m.restartable(outdated) {
		t.Error("an idle outdated harness is not restartable")
	}
}

// An installation slows the disk down for the harness, so it must not run while
// a turn of the agent waits for its first answer, but it must run in the end.
func TestInstallWaitsForTheFirstAnswer(t *testing.T) {
	t.Parallel()
	m := NewManager(nil, nil, nil)
	defer m.cancel()
	c := newHarnessConn(m, "a1", &harness.Adapter{ID: "h", Name: "H"}, nil)
	tn := &turn{sessionID: "s1", agentID: "a1", conn: c}
	m.turns["s1"] = tn
	set := func(f func()) {
		m.mu.Lock()
		defer m.mu.Unlock()
		f()
	}
	for _, step := range []struct {
		name string
		do   func()
		want bool
	}{
		{"opening the session", func() {}, true},
		{"prompt sent", func() { c.promptAt.Store(1); tn.prompting = true }, true},
		{"answering", func() { c.promptAt.Store(0) }, false},
		{"set up again by a retry", func() { tn.prompting = false }, true},
		{"cancelled", func() { tn.cancelled = true }, false},
	} {
		set(step.do)
		if got := m.awaitingAnswer("a1"); got != step.want {
			t.Errorf("%s: awaiting %v, want %v", step.name, got, step.want)
		}
	}
	set(func() { tn.cancelled = false })
	if m.awaitingAnswer("a2") {
		t.Error("another agent's turn counts")
	}

	// A turn that never gets an answer holds it back for the limit only.
	m.holdInstall("a1", 20*time.Millisecond, time.Millisecond)

	held := make(chan struct{})
	go func() { m.holdInstall("a1", time.Hour, time.Millisecond); close(held) }()
	select {
	case <-held:
		t.Fatal("not held while the turn starts")
	case <-time.After(20 * time.Millisecond):
	}
	set(func() { delete(m.turns, "s1") })
	<-held
}

// A thread of Claude Code gets a process of its own. It must run the version
// the connection runs (the selected one, installed in the sandbox), not the
// image's.
func TestClaudeThreadsRunTheSelectedVersion(t *testing.T) {
	t.Parallel()
	m := NewManager(nil, nil, nil)
	defer m.cancel()
	opened := make(chan tunnel.Open, 1)
	ts := tunnel.NewClient("a1", func(_ context.Context, o tunnel.Open) (io.ReadWriteCloser, error) {
		opened <- o
		return nil, errors.New("stop here")
	})
	ad := &harness.Adapter{ID: "claude-code", Name: "Claude Code", Command: []string{"claude", "-p"}}
	hc := newHarnessConn(m, "a1", ad, ts)
	for _, want := range [][]string{ad.Command, {"/home/agent/.agenthold/harnesses/claude-code/9.9.9/claude", "-p"}} {
		hc.command = want
		p := newClaudeProtoClient(hc, nil, nil)
		if _, err := p.ResumeSession(t.Context(), "s1", "/work", nil); err == nil {
			t.Fatal("resume succeeded without a process")
		}
		o := <-opened
		if got := append(slices.Clone(want), "--resume", "s1"); !slices.Equal(o.Cmd, got) || o.Dir != "/work" {
			t.Errorf("thread runs %q in %q, want %q", o.Cmd, o.Dir, got)
		}
	}
	if want := []string{"claude", "-p"}; !slices.Equal(ad.Command, want) {
		t.Errorf("the adapter's command changed to %q", ad.Command)
	}
}
