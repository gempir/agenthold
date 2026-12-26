package sandbox_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/sandbox/fake"
)

// statusDriver lets a test decide what a status check says or does.
type statusDriver struct {
	*fake.Driver
	status func(context.Context, sandbox.ID) (sandbox.Status, error)
}

func (d *statusDriver) Status(ctx context.Context, id sandbox.ID) (sandbox.Status, error) {
	if d.status != nil {
		return d.status(ctx, id)
	}
	return d.Driver.Status(ctx, id)
}

func newReviveFixture(t *testing.T) (*fixture, *statusDriver) {
	t.Helper()
	f := newFixture(t)
	d := &statusDriver{Driver: f.driver}
	f.m = sandbox.NewManager(f.st, d, specFor, nil)
	t.Cleanup(f.m.Close)
	f.createAgent("ag_1", "")
	return f, d
}

// die ends the VM behind the manager's back.
func (f *fixture) die() { must(f.t, f.driver.Stop(f.t.Context(), "fake-ag_1")) }

func (f *fixture) expectStarts(want int) {
	f.t.Helper()
	f.m.Wait()
	if sb, _ := f.driver.Get("fake-ag_1"); sb.Starts != want {
		f.t.Fatalf("%d starts, want %d", sb.Starts, want)
	}
}

func TestReviveStartsDeadMachineOnce(t *testing.T) {
	t.Parallel()
	f, _ := newReviveFixture(t)
	f.die()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := f.m.Revive(t.Context(), "ag_1", nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	f.expectPhase("ag_1", sandbox.PhaseRunning)
	f.expectStarts(2)
}

func TestReviveLeavesMachinesAlone(t *testing.T) {
	t.Parallel()
	says := func(s sandbox.State, err error) func(*fixture, *statusDriver) {
		return func(f *fixture, d *statusDriver) {
			f.die()
			d.status = func(context.Context, sandbox.ID) (sandbox.Status, error) { return sandbox.Status{State: s}, err }
		}
	}
	for name, c := range map[string]struct {
		prepare func(*fixture, *statusDriver)
		want    sandbox.Phase
	}{
		"alive":            {func(*fixture, *statusDriver) {}, sandbox.PhaseRunning},
		"node unreachable": {says("", sandbox.ErrUnreachable), sandbox.PhaseRunning},
		"status timed out": {says("", context.DeadlineExceeded), sandbox.PhaseRunning},
		"failed, stopped":  {says(sandbox.StateStopped, errors.New("cleanup failed")), sandbox.PhaseRunning},
		"missing":          {says(sandbox.StateMissing, nil), sandbox.PhaseRunning},
		"asleep": {func(f *fixture, _ *statusDriver) {
			must(f.t, f.m.Stop(f.t.Context(), "ag_1"))
			f.m.Wait()
		}, sandbox.PhaseSleeping},
		"stopped during the check": {func(f *fixture, d *statusDriver) {
			f.die()
			d.status = func(ctx context.Context, id sandbox.ID) (sandbox.Status, error) {
				must(f.t, f.m.Stop(f.t.Context(), "ag_1"))
				return d.Driver.Status(ctx, id)
			}
		}, sandbox.PhaseSleeping},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, d := newReviveFixture(t)
			c.prepare(f, d)
			if started, err := f.m.Revive(t.Context(), "ag_1", nil); started || err != nil {
				t.Fatalf("started %v, err %v", started, err)
			}
			f.expectPhase("ag_1", c.want)
			f.expectStarts(1)
		})
	}
}

func TestReviveCanBeRefused(t *testing.T) {
	t.Parallel()
	f, _ := newReviveFixture(t)
	f.die()
	refused := errors.New("too little memory")
	if started, err := f.m.Revive(t.Context(), "ag_1", func() error { return refused }); started || !errors.Is(err, refused) {
		t.Fatalf("started %v, err %v", started, err)
	}
	f.expectPhase("ag_1", sandbox.PhaseRunning)
	f.expectStarts(1)
}

func TestReviveGivesUpOnMachineThatKeepsDying(t *testing.T) {
	t.Parallel()
	f, _ := newReviveFixture(t)
	for i := range 3 {
		f.die()
		if started, err := f.m.Revive(t.Context(), "ag_1", nil); !started || err != nil {
			t.Fatalf("revival %d: started %v, err %v", i, started, err)
		}
		f.expectPhase("ag_1", sandbox.PhaseRunning)
	}
	f.die()
	if started, err := f.m.Revive(t.Context(), "ag_1", nil); started || !errors.Is(err, sandbox.ErrKeepsDying) {
		t.Fatalf("started %v, err %v", started, err)
	}
	f.expectStarts(4)
	// By hand it still starts.
	must(t, f.m.Stop(t.Context(), "ag_1"))
	f.expectPhase("ag_1", sandbox.PhaseSleeping)
	must(t, f.m.Start(t.Context(), "ag_1"))
	f.expectPhase("ag_1", sandbox.PhaseRunning)
	f.expectStarts(5)
}
