package sandboxd

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gempir/agenthold/internal/nodecache"
)

func TestGoCacheProgSharesAcrossAgents(t *testing.T) {
	store, err := nodecache.NewStore(t.TempDir(), 10<<20, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := &nodecache.Server{Store: store}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	actionID := sha256.Sum256([]byte("action-pkg-foo"))
	outputID := sha256.Sum256([]byte("output-pkg-foo"))
	payload := []byte("compiled-go-object-data")

	// Agent A: miss -> put -> close (stepped over an io.Pipe like real cmd/go).
	agentADir := t.TempDir()
	pr, pw := io.Pipe()
	outPr, outPw := io.Pipe()
	doneA := make(chan error, 1)
	go func() {
		err := runGoCacheProg(pr, outPw, ts.URL, agentADir, ts.Client())
		_ = outPw.Close()
		doneA <- err
	}()

	encA := json.NewEncoder(pw)
	decA := json.NewDecoder(outPr)

	var handshake goCacheResp
	if err := decA.Decode(&handshake); err != nil {
		t.Fatalf("decode handshake: %v", err)
	}
	if len(handshake.KnownCommands) != 3 {
		t.Fatalf("expected handshake KnownCommands, got %+v", handshake)
	}

	_ = encA.Encode(goCacheReq{ID: 1, Command: "get", ActionID: actionID[:]})
	var getMiss goCacheResp
	if err := decA.Decode(&getMiss); err != nil {
		t.Fatalf("decode get miss: %v", err)
	}
	if getMiss.ID != 1 || !getMiss.Miss {
		t.Fatalf("expected initial miss on agent A: %+v", getMiss)
	}

	_ = encA.Encode(goCacheReq{ID: 2, Command: "put", ActionID: actionID[:], OutputID: outputID[:], BodySize: int64(len(payload))})
	_ = encA.Encode(base64.StdEncoding.EncodeToString(payload))
	var putResp goCacheResp
	if err := decA.Decode(&putResp); err != nil {
		t.Fatalf("decode put resp: %v", err)
	}
	if putResp.ID != 2 || putResp.Err != "" || putResp.DiskPath == "" {
		t.Fatalf("expected put success on agent A: %+v", putResp)
	}

	_ = encA.Encode(goCacheReq{ID: 3, Command: "close"})
	var closeResp goCacheResp
	if err := decA.Decode(&closeResp); err != nil {
		t.Fatalf("decode close resp: %v", err)
	}
	_ = pw.Close()
	if err := <-doneA; err != nil {
		t.Fatalf("agent A gocacheprog: %v", err)
	}

	// Agent B (brand new empty local staging dir on the same node): get -> HIT from shared node cache!
	agentBDir := t.TempDir()
	var inB bytes.Buffer
	encB := json.NewEncoder(&inB)
	_ = encB.Encode(goCacheReq{ID: 1, Command: "get", ActionID: actionID[:]})
	_ = encB.Encode(goCacheReq{ID: 2, Command: "close"})

	var outB bytes.Buffer
	if err := runGoCacheProg(&inB, &outB, ts.URL, agentBDir, ts.Client()); err != nil {
		t.Fatalf("agent B gocacheprog: %v", err)
	}
	respsB := decodeResps(t, &outB)
	byIDB := indexResps(respsB[1:])
	hit := byIDB[1]
	if hit.Miss || hit.Err != "" || !bytes.Equal(hit.OutputID, outputID[:]) || hit.Size != int64(len(payload)) {
		t.Fatalf("expected shared hit on agent B, got %+v", hit)
	}
	diskData, err := os.ReadFile(hit.DiskPath)
	if err != nil || !bytes.Equal(diskData, payload) {
		t.Fatalf("agent B DiskPath mismatch: err=%v data=%q", err, string(diskData))
	}

	// Shared store should record the hit and attribute the bytes to Go.
	stats := store.Stats()
	if stats.Hits < 1 || stats.ByEcosystem[nodecache.EcosystemGo].EntryCount != 1 {
		t.Fatalf("unexpected shared cache stats: %+v", stats)
	}
}

func TestGoCacheProgFallsBackWhenServerDown(t *testing.T) {
	dir := t.TempDir()
	actionID := sha256.Sum256([]byte("action-offline"))
	outputID := sha256.Sum256([]byte("output-offline"))
	payload := []byte("offline-bytes")

	// Start a server and immediately close it so requests fail fast.
	ts := httptest.NewServer(http.NotFoundHandler())
	deadURL := ts.URL
	ts.Close()

	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	_ = enc.Encode(goCacheReq{ID: 1, Command: "put", ActionID: actionID[:], OutputID: outputID[:], BodySize: int64(len(payload))})
	_ = enc.Encode(base64.StdEncoding.EncodeToString(payload))
	_ = enc.Encode(goCacheReq{ID: 2, Command: "close"})

	var out bytes.Buffer
	if err := runGoCacheProg(&in, &out, deadURL, dir, &http.Client{}); err != nil {
		t.Fatalf("offline put failed: %v", err)
	}
	resps := decodeResps(t, &out)
	byID := indexResps(resps[1:])
	if byID[1].Err != "" || byID[1].DiskPath == "" {
		t.Fatalf("expected local put to succeed even when server down: %+v", byID[1])
	}

	// Second run reads back from local staging dir.
	var in2 bytes.Buffer
	enc2 := json.NewEncoder(&in2)
	_ = enc2.Encode(goCacheReq{ID: 1, Command: "get", ActionID: actionID[:]})
	_ = enc2.Encode(goCacheReq{ID: 2, Command: "close"})
	var out2 bytes.Buffer
	if err := runGoCacheProg(&in2, &out2, deadURL, dir, &http.Client{}); err != nil {
		t.Fatalf("offline get failed: %v", err)
	}
	resps2 := decodeResps(t, &out2)
	byID2 := indexResps(resps2[1:])
	if byID2[1].Miss || !bytes.Equal(byID2[1].OutputID, outputID[:]) {
		t.Fatalf("expected local fallback hit: %+v", byID2[1])
	}
}

func decodeResps(t *testing.T, buf *bytes.Buffer) []goCacheResp {
	t.Helper()
	var out []goCacheResp
	for line := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var r goCacheResp
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("decode resp %q: %v", line, err)
		}
		out = append(out, r)
	}
	return out
}

func indexResps(rs []goCacheResp) map[int64]goCacheResp {
	m := make(map[int64]goCacheResp, len(rs))
	for _, r := range rs {
		m[r.ID] = r
	}
	return m
}
