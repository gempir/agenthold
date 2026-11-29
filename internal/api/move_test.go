package api_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/config"
	"github.com/gempir/agenthold/internal/node"
	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/sandbox/fake"
	"github.com/gempir/agenthold/internal/store/db"
)

// secondNode is another edge node of the test cluster, with its own fake
// driver and no tunnel: its machines count as connected once started.
type secondNode struct {
	id     string
	driver *fake.Driver
}

// joinSecondNode registers a node and serves it over an in-memory connection
// (enrollment is tested elsewhere).
func (e *env) joinSecondNode(name string) *secondNode {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	e.t.Cleanup(cancel)
	id := "node_" + name
	if err := e.store.CreateNode(ctx, db.CreateNodeParams{ID: id, Name: name, CertFingerprint: "fp-" + name, CreatedAt: time.Now().Unix()}); err != nil {
		e.t.Fatal(err)
	}
	driver := fake.New(e.t.TempDir())
	local := node.NewLocal(driver, nil)
	local.SetDataDir(e.t.TempDir())
	controllerSide, nodeSide := net.Pipe()
	go e.edge.cluster.Serve(ctx, id, controllerSide)
	go func() {
		_ = node.ServeRemote(ctx, nodeSide, &fixedCapacityNode{local}, node.ServeOptions{SetEgressCA: func(_, _ []byte) error { return nil }})
	}()
	select {
	case got := <-e.edge.connected:
		if got != id {
			e.t.Fatalf("connected %s, want %s", got, id)
		}
	case <-time.After(10 * time.Second):
		e.t.Fatal("second node did not connect")
	}
	return &secondNode{id: id, driver: driver}
}

// waitMove polls the move until it is final.
func waitMove(t *testing.T, c *client, agentID string) gen.AgentMove {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		var mv gen.AgentMove
		expect(t, "get move", c.do("GET", "/agents/"+agentID+"/move", nil, &mv), 200)
		switch mv.State {
		case gen.AgentMoveStateDone, gen.AgentMoveStateFailed, gen.AgentMoveStateCanceled:
			return mv
		}
		if time.Now().After(deadline) {
			t.Fatalf("move did not finish: %+v", mv)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func homeFile(t *testing.T, d *fake.Driver, agentID, name string) (string, bool) {
	t.Helper()
	sb, ok := d.Get(sandbox.ID("fake-" + agentID))
	if !ok {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(sb.HomeDir, name))
	if err != nil {
		return "", false
	}
	return string(data), true
}

// An admin moves a user's sleeping machine to another node: its home goes
// along, the old copy is removed, and it stays asleep there.
func TestAdminMovesSleepingAgent(t *testing.T) {
	e := newEnvWith(t, func(c *config.Config) { c.Auth.Admins = []string{"ops@example.com"} })
	if e.edge == nil {
		t.Skip("needs AGENTHOLD_TEST_NODE=remote")
	}
	ops := e.login("ops", "Ops", "ops@example.com")
	bob := e.login("bob", "Bob", "bob@example.com")
	var ag gen.Agent
	expect(t, "create", bob.do("POST", "/agents", gen.AgentInput{Name: "mover", Harness: ptr("fake")}, &ag), 201)
	e.sandboxes.Wait()
	expect(t, "write", bob.rawStatus("PUT", "/agents/"+ag.Id+"/files/content?path=kept.txt", "kept"), 204)
	expect(t, "stop", bob.do("POST", "/agents/"+ag.Id+"/stop", nil, nil), 202)
	e.sandboxes.Wait()
	second := e.joinSecondNode("korriban")

	expect(t, "owner cannot move", bob.do("POST", "/agents/"+ag.Id+"/move", gen.MoveAgentInput{NodeId: second.id}, nil), 403)
	expect(t, "owner cannot watch", bob.do("GET", "/agents/"+ag.Id+"/move", nil, nil), 403)
	expect(t, "no move yet", ops.do("GET", "/agents/"+ag.Id+"/move", nil, nil), 404)
	expect(t, "unknown node", ops.do("POST", "/agents/"+ag.Id+"/move", gen.MoveAgentInput{NodeId: "node_nope"}, nil), 400)
	expect(t, "same node", ops.do("POST", "/agents/"+ag.Id+"/move", gen.MoveAgentInput{NodeId: *ag.NodeId}, nil), 409)

	var mv gen.AgentMove
	expect(t, "move", ops.do("POST", "/agents/"+ag.Id+"/move", gen.MoveAgentInput{NodeId: second.id}, &mv), 202)
	if mv.ToNodeName != "korriban" || mv.FromNodeName != "edge" || mv.WasRunning {
		t.Fatalf("move = %+v", mv)
	}
	mv = waitMove(t, ops, ag.Id)
	if mv.State != gen.AgentMoveStateDone || mv.Warning != nil || mv.DoneBytes == 0 {
		t.Fatalf("finished move = %+v", mv)
	}
	got := bob.agent(ag.Id)
	if got.NodeName == nil || *got.NodeName != "korriban" || got.State != gen.SandboxStateSleeping || got.Move != nil {
		t.Fatalf("agent after move = %+v", got)
	}
	if data, ok := homeFile(t, second.driver, ag.Id, "kept.txt"); !ok || data != "kept" {
		t.Fatalf("home on the new node: %q %v", data, ok)
	}
	if _, ok := e.driver.Get(sandbox.ID("fake-" + ag.Id)); ok {
		t.Fatal("the old copy was not removed")
	}
	// Destroying it now goes to the new node.
	expect(t, "delete", bob.do("DELETE", "/agents/"+ag.Id, nil, nil), 202)
	e.sandboxes.Wait()
	if _, ok := second.driver.Get(sandbox.ID("fake-" + ag.Id)); ok {
		t.Fatal("delete after a move left the machine on its new node")
	}
}

// A running machine is stopped for the move and started on its new node; a
// failed move leaves it running where it was.
func TestMoveRunningAgent(t *testing.T) {
	e := newEnvWith(t, func(c *config.Config) { c.Auth.Admins = []string{"ops@example.com"} })
	if e.edge == nil {
		t.Skip("needs AGENTHOLD_TEST_NODE=remote")
	}
	ops := e.login("ops", "Ops", "ops@example.com")
	var ag gen.Agent
	expect(t, "create", ops.do("POST", "/agents", gen.AgentInput{Name: "runner", Harness: ptr("fake")}, &ag), 201)
	e.sandboxes.Wait()
	expect(t, "write", ops.rawStatus("PUT", "/agents/"+ag.Id+"/files/content?path=a.txt", "a"), 204)
	second := e.joinSecondNode("korriban")

	second.driver.FailNext("import", errors.New("disk full"))
	expect(t, "move", ops.do("POST", "/agents/"+ag.Id+"/move", gen.MoveAgentInput{NodeId: second.id}, nil), 202)
	mv := waitMove(t, ops, ag.Id)
	e.sandboxes.Wait()
	if mv.State != gen.AgentMoveStateFailed || mv.Error == nil || !mv.WasRunning {
		t.Fatalf("failed move = %+v", mv)
	}
	if got := ops.agent(ag.Id); *got.NodeName != "edge" || got.State != gen.SandboxStateRunning {
		t.Fatalf("after a failed move: node %s state %s (%s)", *got.NodeName, got.State, got.StateError)
	}

	// Hold the copy to see it in progress, then cancel it.
	release := make(chan struct{})
	e.driver.OnExport = func(ctx context.Context, _ sandbox.ID) error {
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	expect(t, "move again", ops.do("POST", "/agents/"+ag.Id+"/move", gen.MoveAgentInput{NodeId: second.id}, nil), 202)
	expect(t, "second move meanwhile", ops.do("POST", "/agents/"+ag.Id+"/move", gen.MoveAgentInput{NodeId: second.id}, nil), 409)
	if got := ops.agent(ag.Id); got.Move == nil || got.State != gen.SandboxStateStopping {
		t.Fatalf("agent while moving = %+v", got)
	}
	expect(t, "start while moving", ops.do("POST", "/agents/"+ag.Id+"/start", nil, nil), 409)
	expect(t, "cancel", ops.do("DELETE", "/agents/"+ag.Id+"/move", nil, nil), 204)
	if mv := waitMove(t, ops, ag.Id); mv.State != gen.AgentMoveStateCanceled {
		t.Fatalf("cancelled move = %+v", mv)
	}
	e.sandboxes.Wait()
	if got := ops.agent(ag.Id); *got.NodeName != "edge" || got.State != gen.SandboxStateRunning {
		t.Fatalf("after cancel: node %s state %s (%s)", *got.NodeName, got.State, got.StateError)
	}
	if _, ok := second.driver.Get(sandbox.ID("fake-" + ag.Id)); ok {
		t.Fatal("a cancelled move left a copy on the new node")
	}

	close(release)
	expect(t, "move for real", ops.do("POST", "/agents/"+ag.Id+"/move", gen.MoveAgentInput{NodeId: second.id}, nil), 202)
	if mv := waitMove(t, ops, ag.Id); mv.State != gen.AgentMoveStateDone {
		t.Fatalf("move = %+v", mv)
	}
	e.sandboxes.Wait()
	got := ops.agent(ag.Id)
	if *got.NodeName != "korriban" || got.State != gen.SandboxStateRunning {
		t.Fatalf("after the move: node %s state %s (%s)", *got.NodeName, got.State, got.StateError)
	}
	if data, ok := homeFile(t, second.driver, ag.Id, "a.txt"); !ok || data != "a" {
		t.Fatalf("home on the new node: %q %v", data, ok)
	}
}
