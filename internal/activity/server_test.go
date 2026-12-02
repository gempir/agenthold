package activity

import (
	"log/slog"
	"os"
	"testing"
)

func TestServerLogTapAndQuery(t *testing.T) {
	sl := NewServerLog()
	lg := slog.New(Tap(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}), New(), sl))
	lg.Debug("hello world", "component", "egress")
	lg.Warn("harness boot", "agent", "ag_1")
	lg.With("component", "audit").Error("boom")
	all, types := sl.Query(ServerQuery{})
	if len(all) != 3 || types["egress"] != 1 || types["harness"] != 1 || types["audit"] != 1 {
		t.Fatalf("%v %v", all, types)
	}
	got, _ := sl.Query(ServerQuery{MinLevel: "warn", Types: []string{"audit", "harness"}, Text: "BOOM"})
	if len(got) != 1 || got[0].Type != "audit" {
		t.Fatalf("%v", got)
	}
	if got, _ := sl.Query(ServerQuery{Agent: "ag_1"}); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	for i := 0; i < KeepServer+10; i++ {
		sl.Add(sl.buf[0].At, slog.LevelInfo, "x", "", "m")
	}
	got, _ = sl.Query(ServerQuery{Limit: 2000})
	if len(got) != 2000 || got[len(got)-1].Seq != int64(KeepServer+13) || len(sl.buf) != KeepServer {
		t.Fatalf("ring broken: %d", len(got))
	}
}
