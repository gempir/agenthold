package api_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/store/db"
)

// holdClones makes copies of disks wait until the returned function is called.
func (e *env) holdClones() (copying <-chan struct{}, finish func(error)) {
	began, end := make(chan struct{}, 8), make(chan error, 8)
	e.driver.OnClone = func(ctx context.Context, _ sandbox.ID) error {
		began <- struct{}{}
		select {
		case err := <-end:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return began, func(err error) { end <- err }
}

func (e *env) newSession(c *client, agentID string) string {
	e.t.Helper()
	var s gen.Session
	expect(e.t, "session", c.do("POST", "/agents/"+agentID+"/sessions", map[string]string{}, &s), 201)
	return s.Id
}

// send sends a message; the returned function waits for the turn's end.
func (e *env) send(c *client, sessionID, msg string) (result func() []gen.SessionEvent) {
	e.t.Helper()
	st := e.stream(c, sessionID, e.lastSeq(c, sessionID))
	expect(e.t, "prompt", c.do("POST", "/sessions/"+sessionID+"/prompt", map[string]string{"text": msg}, nil), 202)
	return func() []gen.SessionEvent { return st.until(isType("turn_end")) }
}

func (e *env) waitNotice(c *client, sessionID, want string) {
	e.t.Helper()
	e.stream(c, sessionID, 0).until(func(ev gen.SessionEvent) bool {
		m, _ := ev.Data["message"].(string)
		return ev.Type == "notice" && strings.Contains(m, want)
	})
}

func answered(t *testing.T, evs []gen.SessionEvent, msg string) {
	t.Helper()
	if got := text(evs); got != "echo: "+msg {
		t.Fatalf("answer %q to %q", got, msg)
	}
	for _, ev := range evs {
		if ev.Type == "retry" || ev.Type == "error" {
			t.Fatalf("%s: %v", ev.Type, ev.Data)
		}
	}
}

// failedAtOnce checks that the turn failed with want and without retries.
func failedAtOnce(t *testing.T, evs []gen.SessionEvent, want string) {
	t.Helper()
	got := ""
	for _, ev := range evs {
		if ev.Type == "retry" {
			t.Fatalf("retried: %v", ev.Data)
		}
		if ev.Type == "error" {
			got, _ = ev.Data["message"].(string)
		}
	}
	if !strings.Contains(got, want) {
		t.Fatalf("error %q, want %q", got, want)
	}
}

func (e *env) starts(agentID string) int {
	sb, _ := e.driver.Get(sandbox.ID("fake-" + agentID))
	return sb.Starts
}

// startClone clones src and returns once its disks are being copied.
func (e *env) startClone(c *client, src gen.Agent, copying <-chan struct{}) gen.Agent {
	e.t.Helper()
	var dst gen.Agent
	expect(e.t, "clone", c.do("POST", "/agents/"+src.Id+"/clone", gen.CloneInput{Name: "copy"}, &dst), 201)
	<-copying
	return dst
}

func TestMessagesDuringAClone(t *testing.T) {
	t.Parallel()
	for name, newEnv := range map[string]func(*testing.T) *env{"local": newEnv, "edge": newRemoteEnv} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			alice := e.login("alice", "Alice", "a@example.com")
			src := e.fakeAgent(alice, "")
			srcSess := e.newSession(alice, src.Id)
			copying, finish := e.holdClones()
			dst := e.startClone(alice, src, copying)
			s1, s2 := e.newSession(alice, dst.Id), e.newSession(alice, dst.Id)

			first, second := e.send(alice, s1, "one"), e.send(alice, s2, "two")
			source := e.send(alice, srcSess, "source")
			e.waitNotice(alice, s1, "to be created")
			e.waitNotice(alice, srcSess, "stopped or copied")
			if n := e.starts(src.Id); n != 1 {
				t.Fatalf("the source was started %d times during the copy", n)
			}
			// Only messages wait for a machine that is being copied.
			if _, err := e.api.Wake(t.Context(), src.Id, func(string) {}); err == nil || !strings.Contains(err.Error(), "stopped or copied") {
				t.Fatalf("Wake without a turn: %v", err)
			}
			finish(nil)
			answered(t, first(), "one")
			answered(t, second(), "two")
			answered(t, source(), "source")
			if a, b := e.starts(dst.Id), e.starts(src.Id); a != 1 || b != 2 {
				t.Fatalf("starts: clone %d, source %d; want 1 and 2", a, b)
			}
		})
	}
}

func TestMessageToACloneThatFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	src := e.fakeAgent(alice, "")
	copying, finish := e.holdClones()
	dst := e.startClone(alice, src, copying)
	s := e.newSession(alice, dst.Id)
	end := e.send(alice, s, "hi")
	e.waitNotice(alice, s, "to be created")
	finish(errors.New("disk full"))
	failedAtOnce(t, end(), "disk full")
	failedAtOnce(t, e.send(alice, s, "again")(), "did not finish")
}

func TestCancelMessageDuringAClone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	src := e.fakeAgent(alice, "")
	copying, finish := e.holdClones()
	dst := e.startClone(alice, src, copying)
	s := e.newSession(alice, dst.Id)
	end := e.send(alice, s, "hi")
	e.waitNotice(alice, s, "to be created")
	expect(t, "cancel", alice.do("POST", "/sessions/"+s+"/cancel", nil, nil), 202)
	end()
	finish(nil)
	e.sandboxes.Wait()
	e.sessions.Wait()
	if st := alice.agent(dst.Id).State; st != gen.SandboxStateSleeping || e.starts(dst.Id) != 0 {
		t.Fatalf("the clone is %s after its message was cancelled", st)
	}
}

func TestDeleteACloneAMessageWaitsFor(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	src := e.fakeAgent(alice, "")
	copying, finish := e.holdClones()
	dst := e.startClone(alice, src, copying)
	werr := make(chan error, 1)
	go func() {
		_, err := e.api.Wake(t.Context(), dst.Id, func(string) {})
		werr <- err
	}()
	expect(t, "delete", alice.do("DELETE", "/agents/"+dst.Id, nil, nil), 202)
	if err := <-werr; err == nil || !strings.Contains(err.Error(), "being deleted") {
		t.Fatalf("Wake of a deleted clone: %v", err)
	}
	finish(nil)
}

// A message sent while the machine falls asleep, or after its user stopped
// it, starts it again as soon as it is down.
func TestMessageWhileStopping(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	ag := e.fakeAgent(alice, "")
	s := e.newSession(alice, ag.Id)
	stopping, finish := e.holdStops()
	expect(t, "stop", alice.do("POST", "/agents/"+ag.Id+"/stop", nil, nil), 202)
	<-stopping
	end := e.send(alice, s, "hi")
	e.waitNotice(alice, s, "stopped or copied")
	// A second click on Stop is refused and changes nothing.
	expect(t, "stop again", alice.do("POST", "/agents/"+ag.Id+"/stop", nil, nil), http.StatusConflict)
	if n := e.starts(ag.Id); n != 1 {
		t.Fatalf("%d starts while stopping", n)
	}
	finish()
	answered(t, end(), "hi")
	if n := e.starts(ag.Id); n != 2 {
		t.Fatalf("%d starts, want 2", n)
	}
}

func (e *env) holdStops() (stopping <-chan struct{}, finish func()) {
	began, end := make(chan struct{}, 8), make(chan struct{})
	prev := e.driver.OnStop
	e.driver.OnStop = func(id sandbox.ID) {
		began <- struct{}{}
		<-end
		if prev != nil {
			prev(id)
		}
	}
	return began, func() { close(end) }
}

// A stop requested while a message waits for a running machine wins.
func TestStopEndsTheWaitForARunningMachine(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	ag := e.fakeAgent(alice, "")
	s := e.newSession(alice, ag.Id)
	// Its sandboxd runs but cannot come back.
	if err := e.store.SetBootToken(t.Context(), db.SetBootTokenParams{BootTokenHash: "other", AgentID: ag.Id}); err != nil {
		t.Fatal(err)
	}
	e.hub.Disconnect(ag.Id)
	for _, ok := e.hub.Session(ag.Id); ok; _, ok = e.hub.Session(ag.Id) {
		time.Sleep(time.Millisecond)
	}
	end := e.send(alice, s, "hi")
	e.waitNotice(alice, s, "Waiting for the sandbox")
	expect(t, "stop", alice.do("POST", "/agents/"+ag.Id+"/stop", nil, nil), 202)
	failedAtOnce(t, end(), "the agent was stopped")
	e.sandboxes.Wait()
	e.sessions.Wait()
	if st := alice.agent(ag.Id).State; st != gen.SandboxStateSleeping || e.starts(ag.Id) != 1 {
		t.Fatalf("the machine is %s after its user stopped it", st)
	}
}
