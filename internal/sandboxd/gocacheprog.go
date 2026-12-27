package sandboxd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// EnvCacheURL is the node-local shared cache base URL injected into guests.
const EnvCacheURL = "AGENTHOLD_CACHE_URL"

const (
	// localGoCacheBudget caps the per-guest local staging directory used to
	// expose DiskPath files to cmd/go while the node holds the full shared cache.
	localGoCacheBudget = 256 << 20
	goCacheHTTPTimeout = 10 * time.Second
)

type goCacheReq struct {
	ID       int64  `json:"ID"`
	Command  string `json:"Command"`
	ActionID []byte `json:"ActionID,omitempty"`
	OutputID []byte `json:"OutputID,omitempty"`
	BodySize int64  `json:"BodySize,omitempty"`
}

type goCacheResp struct {
	ID            int64      `json:"ID"`
	Err           string     `json:"Err,omitempty"`
	KnownCommands []string   `json:"KnownCommands,omitempty"`
	Miss          bool       `json:"Miss,omitempty"`
	OutputID      []byte     `json:"OutputID,omitempty"`
	Size          int64      `json:"Size,omitempty"`
	Time          *time.Time `json:"Time,omitempty"`
	DiskPath      string     `json:"DiskPath,omitempty"`
}

type goCacheMeta struct {
	OutputID string    `json:"outputId"`
	Time     time.Time `json:"time"`
	Size     int64     `json:"size"`
}

// RunGoCacheProg implements Go's GOCACHEPROG JSON-lines protocol (Go 1.24+),
// backed by the node's shared HTTP cache server (AGENTHOLD_CACHE_URL) with a
// bounded local staging directory for DiskPath and transparent local fallback
// whenever the node cache server is unavailable.
func RunGoCacheProg(in io.Reader, out io.Writer) error {
	cacheURL := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvCacheURL)), "/")
	localDir := defaultGoCacheDir()
	return runGoCacheProg(in, out, cacheURL, localDir, &http.Client{
		Timeout: goCacheHTTPTimeout,
		Transport: &http.Transport{
			Proxy:               nil, // talk directly to host gateway, never through HTTPS_PROXY
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     30 * time.Second,
		},
	})
}

func defaultGoCacheDir() string {
	if base := os.Getenv("XDG_CACHE_HOME"); base != "" {
		return filepath.Join(base, "go-build", "node-cache")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".cache", "go-build", "node-cache")
	}
	return filepath.Join(os.TempDir(), "agenthold-gocache")
}

func runGoCacheProg(in io.Reader, out io.Writer, cacheURL, localDir string, client *http.Client) error {
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		return err
	}

	bw := bufio.NewWriterSize(out, 64<<10)
	var outMu sync.Mutex
	writeResp := func(r goCacheResp) error {
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		b = append(b, '\n')
		outMu.Lock()
		defer outMu.Unlock()
		if _, err := bw.Write(b); err != nil {
			return err
		}
		return bw.Flush()
	}

	// Protocol handshake: announce supported commands.
	if err := writeResp(goCacheResp{
		ID:            0,
		KnownCommands: []string{"get", "put", "close"},
	}); err != nil {
		return err
	}

	p := &goCacheProg{
		cacheURL: cacheURL,
		localDir: localDir,
		client:   client,
		pinned:   make(map[string]struct{}),
	}

	dec := json.NewDecoder(bufio.NewReaderSize(in, 256<<10))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)

	for {
		var req goCacheReq
		if err := dec.Decode(&req); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return err
		}

		switch req.Command {
		case "close":
			wg.Wait()
			p.trimLocal(localGoCacheBudget)
			return writeResp(goCacheResp{ID: req.ID})

		case "get":
			sem <- struct{}{}
			wg.Add(1)
			go func(r goCacheReq) {
				defer wg.Done()
				defer func() { <-sem }()
				resp := p.handleGet(r)
				_ = writeResp(resp)
			}(req)

		case "put":
			var body []byte
			if req.BodySize > 0 {
				if err := dec.Decode(&body); err != nil {
					return err
				}
			}
			sem <- struct{}{}
			wg.Add(1)
			go func(r goCacheReq, b []byte) {
				defer wg.Done()
				defer func() { <-sem }()
				resp := p.handlePut(r, b)
				_ = writeResp(resp)
			}(req, body)

		default:
			_ = writeResp(goCacheResp{ID: req.ID, Err: "unknown command: " + req.Command})
		}
	}
	wg.Wait()
	p.trimLocal(localGoCacheBudget)
	return nil
}

type goCacheProg struct {
	cacheURL string
	localDir string
	client   *http.Client

	pinMu  sync.Mutex
	pinned map[string]struct{}
}

func (p *goCacheProg) pin(actionHex string) {
	p.pinMu.Lock()
	p.pinned[actionHex] = struct{}{}
	p.pinMu.Unlock()
}

func (p *goCacheProg) dataPath(actionHex string) string {
	return filepath.Join(p.localDir, actionHex[:2], actionHex+".dat")
}

func (p *goCacheProg) metaPath(actionHex string) string {
	return filepath.Join(p.localDir, actionHex[:2], actionHex+".json")
}

func (p *goCacheProg) handleGet(req goCacheReq) goCacheResp {
	actionHex := hex.EncodeToString(req.ActionID)
	if len(actionHex) < 2 {
		return goCacheResp{ID: req.ID, Miss: true}
	}

	// 1. Check local staging directory first.
	if resp, ok := p.getLocal(req.ID, actionHex); ok {
		p.pin(actionHex)
		return resp
	}

	// 2. Fetch from node-local shared cache server.
	if p.cacheURL == "" {
		return goCacheResp{ID: req.ID, Miss: true}
	}
	ctx, cancel := context.WithTimeout(context.Background(), goCacheHTTPTimeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cacheURL+"/v1/gocache/"+actionHex, nil)
	if err != nil {
		return goCacheResp{ID: req.ID, Miss: true}
	}
	res, err := p.client.Do(httpReq)
	if err != nil {
		return goCacheResp{ID: req.ID, Miss: true}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, res.Body)
		return goCacheResp{ID: req.ID, Miss: true}
	}

	outHex := res.Header.Get("X-Go-Output-Id")
	outID, err := hex.DecodeString(outHex)
	if err != nil || len(outID) == 0 {
		_, _ = io.Copy(io.Discard, res.Body)
		return goCacheResp{ID: req.ID, Miss: true}
	}
	t := time.Now().UTC()
	if ts := res.Header.Get("X-Go-Time"); ts != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			t = parsed
		}
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return goCacheResp{ID: req.ID, Miss: true}
	}
	diskPath, err := p.writeLocal(actionHex, outHex, t, body)
	if err != nil {
		return goCacheResp{ID: req.ID, Miss: true}
	}
	p.pin(actionHex)
	return goCacheResp{
		ID:       req.ID,
		OutputID: outID,
		Size:     int64(len(body)),
		Time:     &t,
		DiskPath: diskPath,
	}
}

func (p *goCacheProg) handlePut(req goCacheReq, body []byte) goCacheResp {
	actionHex := hex.EncodeToString(req.ActionID)
	outHex := hex.EncodeToString(req.OutputID)
	if len(actionHex) < 2 || len(outHex) == 0 {
		return goCacheResp{ID: req.ID, Err: "invalid action or output id"}
	}
	now := time.Now().UTC()
	diskPath, err := p.writeLocal(actionHex, outHex, now, body)
	if err != nil {
		return goCacheResp{ID: req.ID, Err: err.Error()}
	}
	p.pin(actionHex)

	// Upload best-effort to the node's shared cache; never fail the local build
	// if the node cache server is temporarily unavailable or disabled.
	if p.cacheURL != "" {
		ctx, cancel := context.WithTimeout(context.Background(), goCacheHTTPTimeout)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPut, p.cacheURL+"/v1/gocache/"+actionHex, bytes.NewReader(body))
		if err == nil {
			httpReq.Header.Set("X-Go-Output-Id", outHex)
			httpReq.ContentLength = int64(len(body))
			if res, err := p.client.Do(httpReq); err == nil {
				_, _ = io.Copy(io.Discard, res.Body)
				_ = res.Body.Close()
			}
		}
		cancel()
	}

	return goCacheResp{
		ID:       req.ID,
		DiskPath: diskPath,
	}
}

func (p *goCacheProg) getLocal(id int64, actionHex string) (goCacheResp, bool) {
	dp := p.dataPath(actionHex)
	mp := p.metaPath(actionHex)
	raw, err := os.ReadFile(mp)
	if err != nil {
		return goCacheResp{}, false
	}
	var meta goCacheMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return goCacheResp{}, false
	}
	outID, err := hex.DecodeString(meta.OutputID)
	if err != nil || len(outID) == 0 {
		return goCacheResp{}, false
	}
	fi, err := os.Stat(dp)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != meta.Size {
		return goCacheResp{}, false
	}
	now := time.Now()
	_ = os.Chtimes(mp, now, now)
	t := meta.Time
	return goCacheResp{
		ID:       id,
		OutputID: outID,
		Size:     meta.Size,
		Time:     &t,
		DiskPath: dp,
	}, true
}

func (p *goCacheProg) writeLocal(actionHex, outHex string, t time.Time, body []byte) (string, error) {
	dp := p.dataPath(actionHex)
	mp := p.metaPath(actionHex)
	dir := filepath.Dir(dp)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := writeFileAtomic(dp, body, 0o644); err != nil {
		return "", err
	}
	metaBytes, err := json.Marshal(goCacheMeta{OutputID: outHex, Time: t, Size: int64(len(body))})
	if err != nil {
		return "", err
	}
	if err := writeFileAtomic(mp, metaBytes, 0o644); err != nil {
		return "", err
	}
	return dp, nil
}

// trimLocal removes oldest unpinned entries from the guest's staging directory
// once it exceeds budget, keeping agent home disks small while the node holds
// the shared 20 GiB cache.
func (p *goCacheProg) trimLocal(budget int64) {
	type item struct {
		actionHex string
		size      int64
		mod       time.Time
	}
	var items []item
	var total int64

	_ = filepath.WalkDir(p.localDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".dat") {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		actionHex := strings.TrimSuffix(d.Name(), ".dat")
		mod := fi.ModTime()
		if mfi, err := os.Stat(p.metaPath(actionHex)); err == nil && mfi.ModTime().After(mod) {
			mod = mfi.ModTime()
		}
		total += fi.Size()
		items = append(items, item{actionHex: actionHex, size: fi.Size(), mod: mod})
		return nil
	})
	if total <= budget {
		return
	}
	slices.SortFunc(items, func(a, b item) int { return a.mod.Compare(b.mod) })
	p.pinMu.Lock()
	defer p.pinMu.Unlock()
	for _, it := range items {
		if total <= budget {
			break
		}
		if _, ok := p.pinned[it.actionHex]; ok {
			continue
		}
		_ = os.Remove(p.dataPath(it.actionHex))
		_ = os.Remove(p.metaPath(it.actionHex))
		total -= it.size
	}
}
