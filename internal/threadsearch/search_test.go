package threadsearch

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
)

// Small limits, so that little data reaches all of them.
func TestMain(m *testing.M) {
	maxCandidates, maxLogReads = 200, 4
	batchEvents, batchText, batchDelete = 40, 1<<10, 15
	os.Exit(m.Run())
}

// reference is thread search by definition: every event of the log is looked
// at. It is what the server did before there was an index.
const reference = `
SELECT s.id, a.name, e.seq, e.type, e.data
FROM agent_session_events e
JOIN agent_sessions s ON s.id = e.session_id
JOIN agents a ON a.id = s.agent_id
WHERE (a.owner_id = ?1 OR a.team_id IN (
    SELECT tr.team_id FROM team_roles tr JOIN user_roles ur ON ur.role = tr.role WHERE ur.user_id = ?1))
  AND e.type IN ('prompt', 'update', 'error')
  AND INSTR(LOWER(e.data), CAST(?2 AS TEXT)) > 0
ORDER BY s.updated_at DESC, e.seq DESC, s.id
LIMIT ?3`

type result struct {
	Session, Agent string
	Seq            int64
	Text           string
}

func searchReference(t *testing.T, st *store.Store, user, needle string, skip map[string]bool, limit, maxRows int) []result {
	t.Helper()
	rows, err := st.DB.QueryContext(t.Context(), reference, user, needle, maxRows)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	out := []result{}
	for rows.Next() && len(out) < limit {
		var r result
		var typ, data string
		if err := rows.Scan(&r.Session, &r.Agent, &r.Seq, &typ, &data); err != nil {
			t.Fatal(err)
		}
		r.Text = Text(typ, data)
		if seen[r.Session] || skip[r.Session] || r.Text == "" || !strings.Contains(strings.ToLower(r.Text), needle) {
			continue
		}
		seen[r.Session] = true
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func searchIndexed(t *testing.T, st *store.Store, user, needle string, skip map[string]bool, limit int) []result {
	t.Helper()
	ms, err := Search(t.Context(), st, user, needle, skip, limit)
	if err != nil {
		t.Fatalf("search %q: %v", needle, err)
	}
	out := []result{}
	for _, m := range ms {
		out = append(out, result{m.Session.ID, m.AgentName, m.Seq, m.Text})
	}
	return out
}

func compare(t *testing.T, st *store.Store, user, needle string, skip map[string]bool, limit int) []result {
	t.Helper()
	got := searchIndexed(t, st, user, needle, skip, limit)
	want := searchReference(t, st, user, needle, skip, limit, 1<<40)
	// Threads that tie on both sort keys may come in any order: compare those
	// by what decides the order, unless the limit cuts through them.
	key := func(rs []result) []string {
		var ks []string
		for _, r := range rs {
			var at int64
			if err := st.DB.QueryRowContext(t.Context(), `SELECT updated_at FROM agent_sessions WHERE id = ?`, r.Session).Scan(&at); err != nil {
				t.Fatal(err)
			}
			ks = append(ks, fmt.Sprint(at, "/", r.Seq))
		}
		return ks
	}
	if !slices.Equal(key(got), key(want)) {
		t.Fatalf("user %s, needle %q, limit %d:\n got %+v\nwant %+v", user, needle, limit, got, want)
	}
	if len(want) < limit {
		byID := func(a, b result) int { return strings.Compare(a.Session, b.Session) }
		g, w := slices.SortedFunc(slices.Values(got), byID), slices.SortedFunc(slices.Values(want), byID)
		if !slices.Equal(g, w) {
			t.Fatalf("user %s, needle %q:\n got %+v\nwant %+v", user, needle, g, w)
		}
	}
	return got
}

func open(t *testing.T, path string) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func exec(t testing.TB, st *store.Store, query string, args ...any) {
	t.Helper()
	if _, err := st.DB.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func addUser(t testing.TB, st *store.Store, id string) {
	exec(t, st, `INSERT INTO users (id, name, created_at, updated_at) VALUES (?, ?, 1, 1)`, id, id)
}

func addAgent(t testing.TB, st *store.Store, id, owner string) {
	exec(t, st, `INSERT INTO agents (id, owner_id, name, image, cpus, memory_mb, created_at, updated_at) VALUES (?, ?, ?, '', 1, 512, 1, 1)`, id, owner, "agent "+id)
}

// join puts the agent in a team of its own and the user in that team.
func join(t testing.TB, st *store.Store, agent, user string) {
	exec(t, st, `INSERT OR IGNORE INTO roles (name, description, builtin, created_at, updated_at) VALUES (?, '', 0, 0, 0)`, "r-"+agent)
	exec(t, st, `INSERT OR IGNORE INTO teams (id, name, description, created_at, updated_at) VALUES (?1, ?1, '', 0, 0)`, "t-"+agent)
	exec(t, st, `INSERT OR IGNORE INTO team_roles (team_id, role, access) VALUES (?, ?, 'member')`, "t-"+agent, "r-"+agent)
	exec(t, st, `INSERT OR IGNORE INTO user_roles (user_id, source, role) VALUES (?, 'manual', ?)`, user, "r-"+agent)
	exec(t, st, `UPDATE agents SET kind = 'team', team_id = ? WHERE id = ?`, "t-"+agent, agent)
}

func leave(t testing.TB, st *store.Store, agent, user string) {
	exec(t, st, `DELETE FROM user_roles WHERE user_id = ? AND role = ?`, user, "r-"+agent)
}

func addThread(t testing.TB, st *store.Store, id, agent string, updatedAt int64) {
	exec(t, st, `INSERT INTO agent_sessions (id, agent_id, title, created_by, created_at, updated_at) VALUES (?1, ?2, '', (SELECT owner_id FROM agents WHERE id = ?2), 1, ?3)`, id, agent, updatedAt)
}

func addEvent(t testing.TB, st *store.Store, session string, seq int64, typ, data string) {
	t.Helper()
	if err := st.InsertSessionEvent(t.Context(), db.InsertSessionEventParams{SessionID: session, Seq: seq, At: seq, Type: typ, Data: data}); err != nil {
		t.Fatal(err)
	}
}

func js(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func prompt(text string) string { return js(map[string]any{"text": text}) }

func chunk(text string) string {
	return js(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text}})
}

func toolOutput(title, text string) string {
	return js(map[string]any{"sessionUpdate": "tool_call_update", "title": title, "content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": text}}}})
}

func indexer(st *store.Store) *Indexer {
	return &Indexer{Store: st, Log: slog.New(slog.DiscardHandler)}
}

func pass(t *testing.T, st *store.Store) {
	t.Helper()
	if err := indexer(st).Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// checkIndex compares the index, row by row, with the log.
func checkIndex(t *testing.T, st *store.Store) {
	t.Helper()
	want := map[int64]bool{}
	rows, err := st.DB.QueryContext(t.Context(), `
		SELECT x.num << 32 | e.seq, e.type, e.data FROM agent_session_events e JOIN thread_search x ON x.session_id = e.session_id
		WHERE x.pending_from IS NULL OR e.seq < x.pending_from`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var typ, data string
		if err := rows.Scan(&id, &typ, &data); err != nil {
			t.Fatal(err)
		}
		if Text(typ, data) != "" {
			want[id] = true
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	_ = rows.Close()
	for _, q := range []string{
		`SELECT e.id FROM thread_search_events e JOIN thread_search x ON x.num = e.id >> 32
		 WHERE x.pending_from IS NULL OR (e.id & 0xffffffff) < x.pending_from`,
		`SELECT d.id FROM thread_search_text_docsize d JOIN thread_search x ON x.num = d.id >> 32
		 WHERE x.pending_from IS NULL OR (d.id & 0xffffffff) < x.pending_from`,
	} {
		got := map[int64]bool{}
		for _, id := range ids(t, st, q) {
			got[id] = true
			if !want[id] {
				t.Fatalf("index has a row for %d/%d, the log does not\n%s", id>>32, id&0xffffffff, q)
			}
		}
		if len(got) != len(want) {
			t.Fatalf("index has %d rows, want %d\n%s", len(got), len(want), q)
		}
	}
	if n := ids(t, st, `SELECT COUNT(*) FROM thread_search_events e WHERE NOT EXISTS (SELECT 1 FROM thread_search x WHERE x.num = e.id >> 32)`); n[0] != 0 {
		t.Fatalf("%d rows of deleted threads", n[0])
	}
	if n := ids(t, st, `SELECT COUNT(*) FROM thread_search_text_docsize d WHERE NOT EXISTS (SELECT 1 FROM thread_search x WHERE x.num = d.id >> 32)
		AND NOT EXISTS (SELECT 1 FROM thread_search_deleted x WHERE x.num = d.id >> 32)`); n[0] != 0 {
		t.Fatalf("%d rows of deleted threads that will stay", n[0])
	}
	if n := ids(t, st, `SELECT COUNT(*) FROM agent_session_events e WHERE type IN ('prompt', 'update', 'error') AND NOT EXISTS (SELECT 1 FROM thread_search x WHERE x.session_id = e.session_id)`); n[0] != 0 {
		t.Fatalf("%d events of threads the index does not know", n[0])
	}
}

func ids(t *testing.T, st *store.Store, query string) []int64 {
	t.Helper()
	rows, err := st.DB.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSearchCases(t *testing.T) {
	t.Parallel()
	st := open(t, ":memory:")
	addUser(t, st, "u")
	addAgent(t, st, "a", "u")
	big := strings.Repeat("filler words ", 200)
	events := []struct{ typ, data string }{
		{"prompt", prompt("Fix the Zebra-Parser, please")},
		{"prompt", prompt(`say "hello" to C:\temp <div> a && b`)},
		{"prompt", prompt("100% sure_thing under_score 5%")},
		{"prompt", prompt("ÜBER straße Ünïcode ΣΊΣΥΦΟΣ ĞİI ıi K 日本語のテスト 🎉🎊🎈 ab")},
		{"prompt", `{"text":"has über too","user":{"name":"ÜBER"}}`},
		{"prompt", `{"text":"HAS ÄRGER","user":{"name":"ärger"}}`},
		{"prompt", "{\"text\":\"nul\\u0000after-nul \\ud800 lone\"}"},
		{"prompt", `{"text":"\u0065scaped-ascii and a\/slash"}`},
		{"prompt", `{"TEXT":"upper-key"}`},
		{"prompt", prompt("line one\nline two\ttabbed")},
		{"prompt", prompt("")},
		{"prompt", `{"text":["not-a-string"]}`},
		{"prompt", `not json but findme`},
		{"prompt", js(map[string]any{"text": "look at this picture", "images": []string{strings.Repeat("QUJDzebra", 500)}})},
		{"prompt", prompt(big + "needle-at-the-end")},
		{"error", js(map[string]any{"message": "model overloaded"})},
		{"update", chunk("this phrase spans ")},
		{"update", chunk("two chunks")},
		{"update", js(map[string]any{"sessionUpdate": "tool_call", "title": "Run make-lint"})},
		{"update", js(map[string]any{"sessionUpdate": "tool_call", "title": "hidden-title", "content": map[string]any{"text": "shown-content"}})},
		{"update", toolOutput("titled-output", "secret-output")},
		{"notice", js(map[string]any{"message": "a notice-text", "text": "notice-text"})},
		{"turn_end", `{"stopReason":"end_turn"}`},
	}
	for i, e := range events {
		// Each in its own thread, and all of them in one.
		id := fmt.Sprintf("t%02d", i)
		addThread(t, st, id, "a", int64(100+i))
		addEvent(t, st, id, 1, e.typ, e.data)
	}
	addThread(t, st, "all", "a", 50)
	for i, e := range events {
		addEvent(t, st, "all", int64(i+1), e.typ, e.data)
	}
	cases := []struct {
		needle string
		found  int // threads, or -1 to only compare
	}{
		{"zebra-parser", 2},
		{"zebra", 2},
		{"QUJD", 0},
		{"picture", 2},
		{"a", -1},
		{"ab", -1},
		{"zq", 0},
		{"%", 2},
		{"5%", 2},
		{"_", 2},
		{"e_t", 2},
		{"e%t", 0},
		{"*", 0},
		{`"hello"`, 0}, // stored as \"hello\"
		{`hello`, 2},
		{`\temp`, 2}, // stored as \\temp
		{`c:\temp`, 0},
		{"<div>", 0}, // stored as \u003cdiv\u003e
		{"div", 2},
		{"&&", 0},
		{"straße", 2},
		{"über", -1},
		{"ärger", -1},
		{"σίσυφος", -1},
		{"i", -1},
		{"ıi", -1},
		{"ği", -1},
		{"k 日", -1},
		{"k", -1},
		{"日本語", 2},
		{"日本", 2},
		{"日", 2},
		{"本語の", 2},
		{"🎉🎊🎈", 2},
		{"🎉🎊", 2},
		{"🎊", 2},
		{"after-nul", 2},
		{"nul\x00after", 0},
		{"\x00", 0},
		{"\ufffd", -1},
		{"scaped-ascii", 2},
		{"escaped-ascii", 0},
		{"a/slash", 0},
		{"upper-key", 2},
		{"line one", 2},
		{"one\nline", 0},
		{"one line", 0},
		{"not-a-string", 0},
		{"findme", 0},
		{"needle-at-the-end", 2},
		{"overloaded", 2},
		{"phrase spans", 2},
		{"spans two", 0}, // in two chunks
		{"make-lint", 2},
		{"hidden-title", 0},
		{"shown-content", 2},
		{"titled-output", 0}, // its content is a list
		{"secret-output", 0},
		{"notice-text", 0},
		{"or", -1},
		{"and", -1},
		{"near(", 0},
		{`" or "`, 0},
		{"body:", 0},
		{"'", 0},
		{"^fix", 0},
		{"fix  the", 0},
		{strings.Repeat("filler words ", 15), 2},
	}
	check := func(state string) {
		t.Helper()
		for _, c := range cases {
			if got := compare(t, st, "u", c.needle, nil, 1000); c.found >= 0 && len(got) != c.found {
				t.Errorf("%s: %q found %d threads, want %d: %+v", state, c.needle, len(got), c.found, got)
			}
		}
	}
	check("not indexed")
	pass(t, st)
	checkIndex(t, st)
	check("indexed")
	if n := ids(t, st, `SELECT COUNT(*) FROM thread_search WHERE pending_from IS NOT NULL`); n[0] != 0 {
		t.Fatalf("%d threads left to index", n[0])
	}
}

// A term in more events than the text index is asked for.
func TestSearchCommonTerm(t *testing.T) {
	t.Parallel()
	st := open(t, ":memory:")
	for _, u := range []string{"u", "other"} {
		addUser(t, st, u)
		addAgent(t, st, "a-"+u, u)
	}
	addThread(t, st, "old", "a-u", 1)
	addEvent(t, st, "old", 1, "prompt", prompt("common, and a rarity"))
	addThread(t, st, "busy", "a-other", 2)
	exec(t, st, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i <= ?)
		INSERT INTO agent_session_events (session_id, seq, at, type, data) SELECT 'busy', i, 1, 'update', ? FROM n`, maxCandidates, chunk("common words"))
	pass(t, st)
	for _, needle := range []string{"common", "common words", "common,", "rarity", "co"} {
		compare(t, st, "u", needle, nil, 20)
		compare(t, st, "other", needle, nil, 20)
	}
	if got := searchIndexed(t, st, "u", "common", nil, 20); len(got) != 1 || got[0].Session != "old" {
		t.Fatalf("got %+v", got)
	}
}

var vocabulary = strings.Fields(`the of and to in is parser Parser PARSER token stream über Über ÜBER straße 日本語 テスト 🎉 <div> "quoted" C:\dir
	func return err nil if != a_b 100% x'y ΣΑΣ İstanbul K8s naïve foo-bar foo_bar foobar baz(qux) {json} /path/to/file.go &amp; ...`)

func randomText(r *rand.Rand) string {
	var b strings.Builder
	for range 1 + r.IntN(8) {
		b.WriteString(vocabulary[r.IntN(len(vocabulary))])
		b.WriteString([]string{" ", " ", " ", "\n", "", "\x00"}[r.IntN(6)])
	}
	return b.String()
}

func randomEvent(r *rand.Rand) (typ, data string) {
	text := randomText(r)
	switch r.IntN(10) {
	case 0:
		return "prompt", js(map[string]any{"text": text, "user": map[string]string{"name": randomText(r)}})
	case 1:
		return "prompt", js(map[string]any{"text": text, "images": []string{strings.Repeat(randomText(r), 60)}})
	case 2:
		return "error", js(map[string]any{"message": text})
	case 3:
		return "notice", js(map[string]any{"message": text})
	case 4:
		return "turn_end", js(map[string]any{"stopReason": text})
	case 5:
		return "update", toolOutput(text, randomText(r))
	case 6:
		return "update", js(map[string]any{"sessionUpdate": "tool_call", "title": text})
	default:
		return "update", chunk(text)
	}
}

func randomNeedle(r *rand.Rand) string {
	runes := []rune(randomText(r))
	i := r.IntN(len(runes))
	return strings.ToLower(strings.TrimSpace(string(runes[i:min(len(runes), i+1+r.IntN(12))])))
}

// Random histories: whatever happens to threads, and however far the indexer
// got, search returns what reading the whole log returns.
func TestSearchMatchesReference(t *testing.T) {
	t.Parallel()
	for seed := range uint64(4) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(seed, 51))
			st := open(t, ":memory:")
			x := indexer(st)
			users := []string{"u0", "u1", "u2", "u3"}
			agents := []string{"a0", "a1", "a2", "a3", "a4"}
			for _, u := range users {
				addUser(t, st, u)
			}
			for i, a := range agents {
				addAgent(t, st, a, users[i%3]) // u3 has none
			}
			seqs := map[string]int64{}
			var threads []string
			created, searches, hits := 0, 0, 0
			thread := func() string {
				if len(threads) < 4 || len(threads) < int(seed)*4 && r.IntN(8) == 0 {
					id := fmt.Sprintf("s%d", created)
					created++
					addThread(t, st, id, agents[r.IntN(len(agents))], int64(r.IntN(20)))
					threads = append(threads, id)
				}
				return threads[r.IntN(len(threads))]
			}
			for range 320 {
				id := thread()
				switch op := r.IntN(100); {
				case op < 60:
					for range 1 + r.IntN(5) {
						seqs[id]++
						typ, data := randomEvent(r)
						addEvent(t, st, id, seqs[id], typ, data)
					}
				case op < 64: // rewind
					from := 1 + r.Int64N(seqs[id]+1)
					if _, err := st.DeleteSessionEventsFrom(t.Context(), db.DeleteSessionEventsFromParams{SessionID: id, Seq: from}); err != nil {
						t.Fatal(err)
					}
					seqs[id] = min(seqs[id], from-1)
				case op < 66: // edit
					typ, data := randomEvent(r)
					exec(t, st, `UPDATE agent_session_events SET type = ?, data = ? WHERE session_id = ? AND seq = ?`, typ, data, id, 1+r.Int64N(seqs[id]+1))
				case op < 68:
					if err := st.DeleteAgentSession(t.Context(), id); err != nil {
						t.Fatal(err)
					}
					delete(seqs, id)
					threads = slices.DeleteFunc(threads, func(s string) bool { return s == id })
				case op < 72:
					exec(t, st, `UPDATE agent_sessions SET updated_at = ? WHERE id = ?`, r.IntN(20), id)
				case op < 74:
					join(t, st, agents[r.IntN(5)], users[r.IntN(4)])
				case op < 76:
					leave(t, st, agents[r.IntN(5)], users[r.IntN(4)])
				case op < 84:
					if _, err := x.batch(t.Context(), id); err != nil {
						t.Fatal(err)
					}
				case op < 85:
					pass(t, st)
				default:
					skip := map[string]bool{id: r.IntN(2) == 0}
					user, needle, limit := users[r.IntN(4)], randomNeedle(r), 1+r.IntN(8)
					if needle == "" {
						continue
					}
					got := compare(t, st, user, needle, skip, limit)
					searches++
					hits += len(got)
					// Before, a common term could hide threads; none it found is missing.
					before := searchReference(t, st, user, needle, skip, limit, limit*10)
					if len(before) > len(got) {
						t.Fatalf("%q: %d threads before, %d now", needle, len(before), len(got))
					}
				}
			}
			checkIndex(t, st)
			pass(t, st)
			checkIndex(t, st)
			for range 25 {
				if needle := randomNeedle(r); needle != "" {
					compare(t, st, users[r.IntN(4)], needle, nil, 100)
				}
			}
			if hits < 15 {
				t.Fatalf("%d searches found only %d threads", searches, hits)
			}
			// Deleting agents cascades to everything.
			exec(t, st, `DELETE FROM agents`)
			if n := ids(t, st, `SELECT COUNT(*) FROM thread_search_events`); n[0] != 0 {
				t.Errorf("%d rows left before the indexer ran", n[0])
			}
			pass(t, st)
			for _, table := range []string{"thread_search", "thread_search_events", "thread_search_text", "thread_search_text_docsize", "thread_search_deleted"} {
				if n := ids(t, st, `SELECT COUNT(*) FROM `+table); n[0] != 0 {
					t.Errorf("%d rows left in %s", n[0], table)
				}
			}
		})
	}
}

// Appends, rewinds and searches while the indexer runs.
func TestIndexWhileWriting(t *testing.T) {
	t.Parallel()
	st := open(t, filepath.Join(t.TempDir(), "db"))
	addUser(t, st, "u")
	addAgent(t, st, "a", "u")
	// A long thread deleted meanwhile takes several batches to clean up.
	addThread(t, st, "gone", "a", 9)
	for i := range int64(3 * batchDelete) {
		addEvent(t, st, "gone", i+1, "update", chunk("soon-gone"))
	}
	pass(t, st)
	if err := st.DeleteAgentSession(t.Context(), "gone"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	var writers, others sync.WaitGroup
	for w := range 3 {
		id := fmt.Sprintf("s%d", w)
		addThread(t, st, id, "a", int64(w))
		addEvent(t, st, id, 1, "prompt", prompt("always-there"))
		writers.Go(func() {
			r := rand.New(rand.NewPCG(uint64(w), 1))
			seq := int64(1)
			for range 250 {
				if r.IntN(12) == 0 && seq > 2 {
					from := 2 + r.Int64N(seq-1)
					if _, err := st.DeleteSessionEventsFrom(ctx, db.DeleteSessionEventsFromParams{SessionID: id, Seq: from}); err != nil {
						t.Error(err)
					}
					seq = from - 1
				}
				seq++
				typ, data := randomEvent(r)
				if err := st.InsertSessionEvent(ctx, db.InsertSessionEventParams{SessionID: id, Seq: seq, Type: typ, Data: data}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	others.Go(func() {
		for ctx.Err() == nil {
			if err := indexer(st).Pass(ctx); err != nil && ctx.Err() == nil {
				t.Error(err)
			}
		}
	})
	others.Go(func() {
		for ctx.Err() == nil {
			ms, err := Search(ctx, st, "u", "always-there", nil, 10)
			if ctx.Err() == nil && (err != nil || len(ms) != 3) {
				t.Errorf("found %d of 3 threads: %v", len(ms), err)
			}
		}
	})
	writers.Wait()
	cancel()
	others.Wait()
	checkIndex(t, st)
	pass(t, st)
	checkIndex(t, st)
	r := rand.New(rand.NewPCG(9, 9))
	for range 25 {
		if needle := randomNeedle(r); needle != "" {
			compare(t, st, "u", needle, nil, 10)
		}
	}
}

// What the indexer read is rewound and written anew before it stores it.
func TestIndexNoticesRewind(t *testing.T) {
	t.Parallel()
	st := open(t, ":memory:")
	addUser(t, st, "u")
	addAgent(t, st, "a", "u")
	addThread(t, st, "s", "a", 1)
	addEvent(t, st, "s", 1, "prompt", prompt("first"))
	addEvent(t, st, "s", 2, "update", chunk("old-answer"))
	x := indexer(st)
	b, err := x.read(t.Context(), "s")
	if err != nil || len(b.rows) != 2 {
		t.Fatalf("read %+v, %v", b, err)
	}
	if _, err := st.DeleteSessionEventsFrom(t.Context(), db.DeleteSessionEventsFromParams{SessionID: "s", Seq: 2}); err != nil {
		t.Fatal(err)
	}
	addEvent(t, st, "s", 2, "update", chunk("new-answer"))
	if more, err := x.write(t.Context(), b); err != nil || !more {
		t.Fatalf("a stale batch must be read again: more = %v, %v", more, err)
	}
	pass(t, st)
	checkIndex(t, st)
	// Events appended between reading and writing stay to be indexed.
	addEvent(t, st, "s", 3, "update", chunk("third"))
	if b, err = x.read(t.Context(), "s"); err != nil {
		t.Fatal(err)
	}
	addEvent(t, st, "s", 4, "update", chunk("fourth"))
	if _, err := x.write(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	checkIndex(t, st)
	for needle, n := range map[string]int{"old-answer": 0, "new-answer": 1, "third": 1, "fourth": 1} {
		if got := compare(t, st, "u", needle, nil, 10); len(got) != n {
			t.Errorf("%q: found %d, want %d", needle, len(got), n)
		}
	}
	// The thread is deleted before its batch is written.
	if b, err = x.read(t.Context(), "s"); err != nil || b == nil {
		t.Fatal(b, err)
	}
	if err := st.DeleteAgentSession(t.Context(), "s"); err != nil {
		t.Fatal(err)
	}
	if _, err := x.write(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	if n := ids(t, st, `SELECT COUNT(*) FROM thread_search_events`); n[0] != 0 {
		t.Fatalf("%d rows of a deleted thread", n[0])
	}
}

// Search never returns text of threads the user cannot open.
func TestSearchAccess(t *testing.T) {
	t.Parallel()
	st := open(t, ":memory:")
	for _, u := range []string{"owner", "friend", "stranger"} {
		addUser(t, st, u)
	}
	addAgent(t, st, "a", "owner")
	addAgent(t, st, "b", "stranger")
	addThread(t, st, "s", "a", 1)
	addEvent(t, st, "s", 1, "prompt", prompt("top-secret plan 9z"))
	check := func(want map[string]int) {
		t.Helper()
		for user, n := range want {
			for _, needle := range []string{"top-secret", "9z", "z"} {
				if got := compare(t, st, user, needle, nil, 10); len(got) != n {
					t.Fatalf("%s finds %d threads with %q, want %d", user, len(got), needle, n)
				}
			}
		}
	}
	for range 2 { // from the log, then from the index
		check(map[string]int{"owner": 1, "friend": 0, "stranger": 0, "nobody": 0})
		join(t, st, "a", "friend")
		check(map[string]int{"owner": 1, "friend": 1, "stranger": 0})
		leave(t, st, "a", "friend")
		check(map[string]int{"owner": 1, "friend": 0, "stranger": 0})
		pass(t, st)
	}
	exec(t, st, `UPDATE agents SET owner_id = 'stranger' WHERE id = 'a'`)
	check(map[string]int{"owner": 0, "friend": 0, "stranger": 1})
}

// Indexing carries on where it was after a restart, and a backup has the index.
func TestIndexSurvivesRestartAndSnapshot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st := open(t, filepath.Join(dir, "db"))
	addUser(t, st, "u")
	addAgent(t, st, "a", "u")
	addThread(t, st, "s", "a", 1)
	for i := range int64(2 * batchEvents) {
		addEvent(t, st, "s", i+1, "update", chunk(fmt.Sprintf("word%d", i+1)))
	}
	addThread(t, st, "gone", "a", 2)
	addEvent(t, st, "gone", 1, "prompt", prompt("word1 of another thread"))
	if more, err := indexer(st).batch(t.Context(), "s"); err != nil || !more {
		t.Fatalf("more = %v, %v", more, err)
	}
	check := func(st *store.Store) {
		t.Helper()
		checkIndex(t, st)
		for _, needle := range []string{"word1", "word39", "word40", "word41", "word80", "word81", "d7"} {
			compare(t, st, "u", needle, nil, 10)
		}
	}
	snapshot := func(name string) *store.Store {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := st.Snapshot(t.Context(), path); err != nil {
			t.Fatal(err)
		}
		return open(t, path)
	}
	check(st)
	half := snapshot("half")
	check(half)
	pass(t, half)
	check(half)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = open(t, filepath.Join(dir, "db"))
	check(st)
	pass(t, st)
	check(st)
	if err := st.DeleteAgentSession(t.Context(), "gone"); err != nil {
		t.Fatal(err)
	}
	full := snapshot("full")
	check(full)
	addEvent(t, full, "s", 81, "update", chunk("word81"))
	check(full)
	pass(t, full)
	check(full)
	if n := ids(t, full, `SELECT COUNT(*) FROM thread_search_events`); n[0] != 81 {
		t.Fatalf("%d events indexed, want 81", n[0])
	}
}

// A damaged or missing text index costs speed, not results, writes or deletes,
// and is replaced.
func TestBrokenIndex(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	good := open(t, ":memory:")
	addUser(t, good, "u")
	addAgent(t, good, "a", "u")
	for i := range int64(8) {
		id := fmt.Sprintf("s%d", i)
		addThread(t, good, id, "a", i)
		for seq := range int64(20) {
			addEvent(t, good, id, seq+1, "update", chunk(fmt.Sprintf("findme word%d in %s", seq, id)))
		}
	}
	pass(t, good)
	for name, damage := range map[string]string{
		"garbage":   `UPDATE thread_search_text_data SET block = x'ffffffffffffffffffffffff'`,
		"no config": `DROP TABLE thread_search_text_config`,
		"missing":   `DROP TABLE thread_search_text`,
	} {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-"))
		if err := good.Snapshot(t.Context(), path); err != nil {
			t.Fatal(err)
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := open(t, path)
			exec(t, st, damage)
			if err := st.Close(); err != nil { // forget what is cached
				t.Fatal(err)
			}
			st = open(t, path)
			check := func(threads int) {
				t.Helper()
				for _, needle := range []string{"word7", "in s3", "nowhere", "in"} {
					compare(t, st, "u", needle, nil, 20)
				}
				if got := compare(t, st, "u", "findme", nil, 20); len(got) != threads {
					t.Fatalf("found %d of %d threads", len(got), threads)
				}
			}
			check(8)
			addEvent(t, st, "s1", 21, "prompt", prompt("written meanwhile"))
			if _, err := st.DeleteSessionEventsFrom(t.Context(), db.DeleteSessionEventsFromParams{SessionID: "s2", Seq: 5}); err != nil {
				t.Fatal(err)
			}
			if err := st.DeleteAgentSession(t.Context(), "s3"); err != nil {
				t.Fatal(err)
			}
			check(7)
			x := indexer(st)
			for range 2 {
				err := x.passOrRebuild(t.Context())
				// Without its settings SQLite cannot even drop the index.
				if (err != nil) != (name == "no config") {
					t.Fatal(err)
				}
				check(7)
			}
			if name == "no config" {
				return
			}
			checkIndex(t, st)
			if n := ids(t, st, `SELECT COUNT(*) FROM thread_search WHERE pending_from IS NOT NULL`); !x.rebuilt || n[0] != 0 {
				t.Fatalf("rebuilt = %v, %d threads not indexed", x.rebuilt, n[0])
			}
		})
	}
}

// Threads being deleted wait under a placeholder agent of nobody's: they are
// not found and not indexed, and do not hold up others.
func TestThreadsBeingDeleted(t *testing.T) {
	t.Parallel()
	st := open(t, ":memory:")
	addUser(t, st, "u")
	addUser(t, st, "deleted")
	addAgent(t, st, "a", "u")
	addAgent(t, st, "deleted_x", "deleted")
	for _, id := range []string{"indexed", "new", "kept"} {
		addThread(t, st, id, "a", 1)
		addEvent(t, st, id, 1, "prompt", prompt("a secret of "+id))
		if id == "indexed" {
			pass(t, st)
		}
	}
	exec(t, st, `UPDATE agent_sessions SET agent_id = 'deleted_x' WHERE id <> 'kept'`)
	check := func() {
		t.Helper()
		for _, needle := range []string{"secret", "se"} {
			if got := compare(t, st, "u", needle, nil, 10); len(got) != 1 || got[0].Session != "kept" {
				t.Fatalf("found %+v", got)
			}
		}
	}
	check()
	pass(t, st)
	check()
	if n := ids(t, st, `SELECT pending_from IS NULL FROM thread_search ORDER BY session_id`); !slices.Equal(n, []int64{1, 1, 0}) {
		t.Fatalf("indexed (indexed, kept, new): %v", n)
	}
	exec(t, st, `DELETE FROM agents WHERE id = 'deleted_x'`)
	pass(t, st)
	checkIndex(t, st)
	if n := ids(t, st, `SELECT COUNT(*) FROM thread_search_text_docsize`); n[0] != 1 {
		t.Fatalf("%d events indexed, want 1", n[0])
	}
}
