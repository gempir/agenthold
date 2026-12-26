package api_test

import (
	"testing"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/sandbox"
)

func TestMessageRevivesMachineWhoseVMDied(t *testing.T) {
	t.Parallel()
	for name, newEnv := range map[string]func(*testing.T) *env{"local": newEnv, "edge": newRemoteEnv} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			alice := e.login("alice", "Alice", "a@example.com")
			ag := e.fakeAgent(alice, "")
			var sess gen.Session
			alice.do("POST", "/agents/"+ag.Id+"/sessions", map[string]string{}, &sess)
			e.turnText(alice, sess.Id, "hello")
			id := sandbox.ID("fake-" + ag.Id)

			// A lost tunnel alone is no reason to restart the machine.
			e.hub.Disconnect(ag.Id)
			if got, _ := e.turnText(alice, sess.Id, "tunnel lost"); got != "echo: tunnel lost" {
				t.Fatalf("answer %q", got)
			}
			if sb, _ := e.driver.Get(id); sb.Starts != 1 {
				t.Fatalf("%d starts after a lost tunnel, want 1", sb.Starts)
			}

			if err := e.driver.Stop(t.Context(), id); err != nil { // behind the manager's back
				t.Fatal(err)
			}
			if got, _ := e.turnText(alice, sess.Id, "VM died"); got != "echo: VM died" {
				t.Fatalf("answer %q", got)
			}
			if sb, _ := e.driver.Get(id); sb.Starts != 2 {
				t.Fatalf("%d starts after the VM died, want 2", sb.Starts)
			}
			if s := alice.agent(ag.Id).State; s != gen.SandboxStateRunning {
				t.Fatalf("state %s", s)
			}
		})
	}
}
