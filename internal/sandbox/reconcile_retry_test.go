package sandbox_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/sandbox/fake"
	"github.com/gempir/agenthold/internal/store/db"
)

var errSlowAPI = errors.New("firecracker GET /: Client.Timeout exceeded")

// slowNode is a node over the fake driver with the Firecracker driver's
// firewall contract: a restart begins with no machine let through, Attach lets
// a machine through only while it runs, and stopping it closes it again.
type slowNode struct {
	*fake.Driver

	mu         sync.Mutex
	open       map[sandbox.ID]bool
	statusFail map[sandbox.ID]int // failures left; negative: for ever
	attachFail map[sandbox.ID]int
	statuses   map[sandbox.ID]int
	attaches   map[sandbox.ID]int
	onStatus   func(sandbox.ID) // called before a status is answered
	unreach    bool
	waitErr    error
}

func newSlowNode(d *fake.Driver) *slowNode {
	return &slowNode{
		Driver: d, open: map[sandbox.ID]bool{}, statusFail: map[sandbox.ID]int{}, attachFail: map[sandbox.ID]int{},
		statuses: map[sandbox.ID]int{}, attaches: map[sandbox.ID]int{},
	}
}

func take(m map[sandbox.ID]int, id sandbox.ID) bool {
	if m[id] > 0 {
		m[id]--
		return true
	}
	return m[id] < 0
}

func (n *slowNode) Name(context.Context) (string, error)                 { return "fake", nil }
func (n *slowNode) WaitConnected(context.Context, string) error          { return n.waitErr }
func (n *slowNode) Disconnect(context.Context, string) error             { return nil }
func (n *slowNode) SetTunnelToken(context.Context, string, string) error { return nil }
func (n *slowNode) DestroyOn(ctx context.Context, _ string, id sandbox.ID) error {
	return n.Destroy(ctx, id, sandbox.DestroyOpts{})
}

func (n *slowNode) MoveHome(ctx context.Context, _ sandbox.ID, _, _ string, spec sandbox.Spec, _ func(int64, int64)) (sandbox.ID, error) {
	spec.AgentID += "-moved"
	return n.Create(ctx, spec)
}

func (n *slowNode) Status(ctx context.Context, id sandbox.ID) (sandbox.Status, error) {
	n.mu.Lock()
	n.statuses[id]++
	fail, hook := take(n.statusFail, id), n.onStatus
	unreach := n.unreach
	n.mu.Unlock()
	if hook != nil {
		hook(id)
	}
	if unreach {
		return sandbox.Status{}, fmt.Errorf("node: %w", sandbox.ErrUnreachable)
	}
	if fail {
		return sandbox.Status{}, errSlowAPI
	}
	return n.Driver.Status(ctx, id)
}

func (n *slowNode) Attach(_ context.Context, id sandbox.ID) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.attaches[id]++
	if take(n.attachFail, id) {
		return errors.New("netlink timeout")
	}
	if sb, ok := n.Get(id); ok && sb.State == sandbox.StateRunning {
		n.open[id] = true
	}
	return nil
}

func (n *slowNode) Start(ctx context.Context, id sandbox.ID, b sandbox.Boot) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.open[id] = true
	return n.Driver.Start(ctx, id, b)
}

func (n *slowNode) Stop(ctx context.Context, id sandbox.ID) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.open, id)
	return n.Driver.Stop(ctx, id)
}

func (n *slowNode) Destroy(ctx context.Context, id sandbox.ID, o sandbox.DestroyOpts) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.open, id)
	return n.Driver.Destroy(ctx, id, o)
}

func (n *slowNode) isOpen(id string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.open[sandbox.ID(id)]
}

func (n *slowNode) count(m map[sandbox.ID]int, id string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return m[sandbox.ID(id)]
}

// slowRestart replaces the manager by one of a server that was just started: the
// machines still run, the firewall lets none of them through.
func (f *fixture) slowRestart(delays ...time.Duration) (*slowNode, *bytes.Buffer) {
	f.t.Helper()
	f.m.Close()
	n, logs := newSlowNode(f.driver), &bytes.Buffer{}
	f.m = sandbox.NewManagerWithNode(f.st, n, specFor, sandbox.Options{}, slog.New(slog.NewTextHandler(logs, nil)))
	f.m.SetRetryDelays(delays...)
	f.t.Cleanup(f.m.Close)
	return n, logs
}

func repeat(d time.Duration, n int) []time.Duration {
	out := make([]time.Duration, n)
	for i := range out {
		out[i] = d
	}
	return out
}

func TestReconcileAttachesRunningMachineWhoseStatusFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.createAgent("ag_1", "img")
	n, _ := f.slowRestart(repeat(time.Millisecond, 5)...)
	n.statusFail["fake-ag_1"] = 3
	must(t, f.m.Reconcile(t.Context()))
	if !n.isOpen("fake-ag_1") {
		t.Fatal("still cut off after reconcile")
	}
	f.expectPhase("ag_1", sandbox.PhaseRunning)
	if got := n.count(n.statuses, "fake-ag_1"); got != 4 {
		t.Fatalf("%d status calls, want 3 failures and one success", got)
	}
}

func TestReconcileRetriesFailedAttach(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.createAgent("ag_1", "img")
	// Interrupted mid-stop: the retry must survive its own phase change.
	must(t, f.st.SetSandboxState(t.Context(), db.SetSandboxStateParams{State: "stopping", AgentID: "ag_1"}))
	n, _ := f.slowRestart(repeat(time.Millisecond, 5)...)
	n.attachFail["fake-ag_1"] = 2
	must(t, f.m.Reconcile(t.Context()))
	f.expectPhase("ag_1", sandbox.PhaseRunning)
	if !n.isOpen("fake-ag_1") {
		t.Fatal("a failed attach was not retried")
	}
}

func TestReconcileRetryResolvesInterruptedPhases(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.createAgent("ag_stop", "img")
	f.createAgent("ag_asleep", "img")
	must(t, f.m.Stop(t.Context(), "ag_asleep"))
	f.m.Wait()
	for _, id := range []string{"ag_stop", "ag_asleep"} {
		must(t, f.st.SetSandboxState(t.Context(), db.SetSandboxStateParams{State: "stopping", AgentID: id}))
	}
	n, _ := f.slowRestart(repeat(time.Millisecond, 5)...)
	n.statusFail["fake-ag_stop"], n.statusFail["fake-ag_asleep"] = 2, 2
	must(t, f.m.Reconcile(t.Context()))
	if n.isOpen("fake-ag_stop") {
		t.Fatal("a machine that is not known to be running was let through without a status")
	}
	f.expectPhase("ag_stop", sandbox.PhaseRunning)
	f.expectPhase("ag_asleep", sandbox.PhaseSleeping)
	if !n.isOpen("fake-ag_stop") || n.isOpen("fake-ag_asleep") {
		t.Fatalf("let through: %v", n.open)
	}
}

func TestReconcileRetryGivesUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.createAgent("ag_1", "img")
	n, logs := f.slowRestart(repeat(time.Millisecond, 8)...)
	n.statusFail["fake-ag_1"] = -1
	must(t, f.m.Reconcile(t.Context()))
	f.expectPhase("ag_1", sandbox.PhaseRunning)
	if got := n.count(n.statuses, "fake-ag_1"); got != 9 {
		t.Fatalf("%d status calls, want 9", got)
	}
	if !n.isOpen("fake-ag_1") {
		t.Fatal("cut off")
	}
	if got := strings.Count(logs.String(), "\n"); got != 2 {
		t.Fatalf("%d log lines, want 2:\n%s", got, logs)
	}
}

func TestReconcileRetryStopsOnShutdownAndUnreachable(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.createAgent("ag_1", "img")
	n, _ := f.slowRestart(time.Hour)
	n.statusFail["fake-ag_1"] = -1
	must(t, f.m.Reconcile(t.Context()))
	began := time.Now()
	f.m.Close()
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("close took %s", took)
	}

	n, _ = f.slowRestart(repeat(time.Millisecond, 50)...)
	n.statusFail["fake-ag_1"] = 1
	n.onStatus = func(sandbox.ID) { n.mu.Lock(); n.unreach = n.statuses["fake-ag_1"] > 1; n.mu.Unlock() }
	must(t, f.m.Reconcile(t.Context()))
	f.m.Wait()
	if got := n.count(n.statuses, "fake-ag_1"); got > 3 {
		t.Fatalf("%d status calls on a node that is gone", got)
	}
}

// Whatever happens to a machine while its retry waits, or while the retry is
// asking for its status, the retry neither lets a machine through that does
// not run nor overwrites what the operation persisted.
func TestReconcileRetryRacesWithOperations(t *testing.T) {
	t.Parallel()
	const id, sid = "ag_1", "fake-ag_1"
	ops := map[string]struct {
		run   func(f *fixture) error
		phase sandbox.Phase // "" = destroyed
		open  bool
		sid   string // the machine afterwards, if another
	}{
		"stop":    {func(f *fixture) error { return f.m.Stop(f.t.Context(), id) }, sandbox.PhaseSleeping, false, ""},
		"destroy": {func(f *fixture) error { return f.m.Destroy(f.t.Context(), id) }, "", false, ""},
		"rebuild": {func(f *fixture) error { return f.m.Rebuild(f.t.Context(), id) }, sandbox.PhaseRunning, true, ""},
		"restart": {func(f *fixture) error {
			if err := f.m.Stop(f.t.Context(), id); err != nil {
				return err
			}
			for f.m.Start(f.t.Context(), id) != nil { // until the stop is done
				time.Sleep(100 * time.Microsecond)
			}
			return nil
		}, sandbox.PhaseRunning, true, ""},
		"clone": {func(f *fixture) error {
			start, err := f.provisionClone(id, "ag_copy")
			if err == nil {
				start()
			}
			return err
		}, sandbox.PhaseRunning, true, ""},
		"move": {func(f *fixture) error {
			_, err := f.m.Move(f.t.Context(), id, sandbox.Placement{NodeID: "node_2", Driver: "fake"})
			return err
		}, sandbox.PhaseRunning, true, "fake-ag_1-moved"},
	}
	for name, op := range ops {
		for _, during := range []bool{false, true} { // before the retry, or inside its status call
			for _, slow := range []int{1, 2, 4} {
				t.Run(fmt.Sprintf("%s/during=%v/%d", name, during, slow), func(t *testing.T) {
					t.Parallel()
					f := newFixture(t)
					f.createAgent(id, "img")
					must(t, f.st.CreateNode(t.Context(), db.CreateNodeParams{ID: "node_2", Name: "n2", CertFingerprint: "x", CreatedAt: 1}))
					n, logs := f.slowRestart(repeat(300*time.Microsecond, 30)...)
					n.statusFail[sid] = slow
					opErr := make(chan error, 1)
					if during {
						var once sync.Once
						n.onStatus = func(sandbox.ID) {
							if n.count(n.statuses, sid) != 2 {
								return
							}
							once.Do(func() {
								go func() { opErr <- op.run(f) }()
								time.Sleep(3 * time.Millisecond) // the operation is queued behind the retry
							})
						}
					}
					must(t, f.m.Reconcile(t.Context()))
					if !during {
						opErr <- op.run(f)
					}
					must(t, <-opErr)
					f.m.Wait()
					want := string(sid)
					if op.sid != "" {
						want = op.sid
						if n.isOpen(sid) {
							t.Error("the old copy is let through")
						}
					}
					if n.isOpen(want) != op.open {
						t.Errorf("let through = %v, want %v\n%s", !op.open, op.open, logs)
					}
					if n.isOpen("fake-ag_copy") {
						t.Error("a sleeping clone is let through")
					}
					for sid := range n.open {
						if sb, ok := n.Get(sid); !ok || sb.State != sandbox.StateRunning {
							t.Errorf("%s is let through but does not run", sid)
						}
					}
					if op.phase == "" {
						if _, err := f.st.GetSandbox(t.Context(), id); err == nil {
							t.Error("still there")
						}
						return
					}
					f.expectPhase(id, op.phase)
				})
			}
		}
	}
}

// A pending retry decides nothing from an old row, even when the machine is in
// the same phase again.
func TestReconcileRetryLeavesNewerStateAlone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.createAgent("ag_1", "img")
	n, _ := f.slowRestart(time.Second)
	n.statusFail["fake-ag_1"] = 1
	must(t, f.m.Reconcile(t.Context()))
	must(t, f.st.SetBootToken(t.Context(), db.SetBootTokenParams{BootTokenHash: "newer boot", AgentID: "ag_1"}))
	f.m.Wait()
	if got := n.count(n.statuses, "fake-ag_1"); got != 1 {
		t.Fatalf("the retry asked for a machine that was booted again (%d calls)", got)
	}
}

func TestReconcileAgainReplacesRetry(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.createAgent("ag_1", "img")
	n, _ := f.slowRestart(time.Second)
	n.statusFail["fake-ag_1"] = 5
	for range 5 { // a node that keeps reconnecting
		must(t, f.m.Reconcile(t.Context()))
	}
	f.m.Wait()
	if got := n.count(n.statuses, "fake-ag_1"); got != 6 {
		t.Fatalf("%d status calls, want 5 reconciles and one retry", got)
	}
}

func TestReconcileManyMachinesFewSlow(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for i := range 20 {
		f.createAgent(fmt.Sprintf("ag_%02d", i), "img")
	}
	n, _ := f.slowRestart(repeat(time.Millisecond, 8)...)
	slow := []string{"fake-ag_00", "fake-ag_07", "fake-ag_19"}
	for i, id := range slow {
		n.statusFail[sandbox.ID(id)] = i + 1
	}
	must(t, f.m.Reconcile(t.Context()))
	for i := range 20 {
		if !n.isOpen(fmt.Sprintf("fake-ag_%02d", i)) {
			t.Errorf("machine %d is cut off", i)
		}
	}
	f.m.Wait()
	for i := range 20 {
		id, want := fmt.Sprintf("ag_%02d", i), 1
		for j, s := range slow {
			if s == "fake-"+id {
				want = j + 2
			}
		}
		if got := n.count(n.statuses, "fake-"+id); got != want {
			t.Errorf("%s: %d status calls, want %d", id, got, want)
		}
	}
}

func TestDisconnectedBootReconcilesOnReturn(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.createAgent("ag_1", "img")
	must(t, f.m.Stop(t.Context(), "ag_1"))
	f.m.Wait()
	n, _ := f.slowRestart()
	n.waitErr = sandbox.ErrUnreachable
	must(t, f.m.Start(t.Context(), "ag_1"))
	f.m.Wait()
	f.expectPhase("ag_1", sandbox.PhaseStarting)
	n.waitErr = nil
	must(t, f.m.Reconcile(t.Context()))
	f.expectPhase("ag_1", sandbox.PhaseRunning)
}

func TestCloneResumeSurvivesUnavailableStatus(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := t.Context()
	f.createAgent("ag_1", "img")
	must(t, f.m.Stop(ctx, "ag_1"))
	f.m.Wait()
	must(t, f.st.SetSandboxState(ctx, db.SetSandboxStateParams{State: "stopping", AgentID: "ag_1"}))
	must(t, f.st.SetSandboxResume(ctx, db.SetSandboxResumeParams{AgentID: "ag_1", Resume: 1}))
	n, _ := f.slowRestart()
	n.unreach = true
	must(t, f.m.Reconcile(ctx))
	f.expectPhase("ag_1", sandbox.PhaseStopping)
	n.unreach = false
	must(t, f.m.Reconcile(ctx))
	f.expectPhase("ag_1", sandbox.PhaseRunning)
	row, err := f.st.GetSandbox(ctx, "ag_1")
	must(t, err)
	if row.Resume != 0 {
		t.Fatal("resume marker survived successful reconcile")
	}
}
