package session

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/tunnel"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func TestSlowSetupLogsTheMachine(t *testing.T) {
	t.Parallel()
	var out syncBuffer
	m := NewManager(nil, nil, slog.New(slog.NewTextHandler(&out, nil)))
	defer m.cancel()
	ts := tunnel.NewClient("a1", func(_ context.Context, o tunnel.Open) (io.ReadWriteCloser, error) {
		here, there := net.Pipe()
		go func() { _ = tunnel.WriteJSON(there, tunnel.ExecReply{Output: "load=9.00\n"}) }()
		return here, nil
	})
	c := newHarnessConn(m, "a1", &harness.Adapter{ID: "h", Name: "H"}, ts)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { m.logSlowSetup(ctx, c, "session/new", time.Millisecond, time.Millisecond); close(done) }()
	for strings.Count(out.String(), "machine=\"load=9.00\"") < 2 {
		if t.Context().Err() != nil {
			t.Fatal("not logged")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if !strings.Contains(out.String(), "session/new is slow") {
		t.Errorf("log: %s", out.String())
	}

	// A request that is answered in time logs nothing.
	n := len(out.String())
	m.logSlowSetup(ctx, c, "session/new", time.Hour, time.Hour)
	if got := out.String()[n:]; got != "" {
		t.Errorf("logged %s", got)
	}
}

func TestMachineScript(t *testing.T) {
	t.Parallel()
	if _, err := os.Stat("/proc/diskstats"); err != nil {
		t.Skip("needs Linux")
	}
	out, err := exec.CommandContext(t.Context(), "bash", "-c", machineScript).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !regexp.MustCompile(`^load=[\d.]+/[\d.]+/[\d.]+ cpu=\d+/\d+/\d+/\d+/\d+ MemAvailable=\d+ Dirty=\d+ Writeback=\d+( vd\w+=\d+/\d+/\d+)* waiting=.*\n$`).Match(out) {
		t.Errorf("printed %q", out)
	}
}
