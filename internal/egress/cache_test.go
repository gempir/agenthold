package egress

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/gempir/agenthold/internal/nodecache"
)

func TestProxySharedHTTPSCache(t *testing.T) {
	ca, err := LoadOrCreateCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := nodecache.NewStore(t.TempDir(), 10<<20, nil)
	if err != nil {
		t.Fatal(err)
	}

	var upstreamHits atomic.Int32
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte("shared-npm-tarball-payload"))
	}))
	defer up.Close()
	upAddr := up.Listener.Addr().String()

	// Two distinct agents sharing the same node proxy + cache.
	agent1 := &Agent{ID: "agent-1"}
	agent2 := &Agent{ID: "agent-2"}
	var curAgent atomic.Pointer[Agent]
	curAgent.Store(agent1)

	proxy := &Proxy{
		CA: ca,
		Agents: agentFunc(func(context.Context, netip.Addr) (*Agent, error) {
			return curAgent.Load(), nil
		}),
		Cache:     nodecache.NewHTTPCache(store),
		Reachable: func(netip.Addr) bool { return true },
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, upAddr)
		},
		UpstreamRoots: up.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs,
	}
	// Make upstream TLS verification accept the httptest server cert for registry.npmjs.org.
	proxy.upstreamTransport().TLSClientConfig.ServerName = "example.com"
	proxy.upstreamTransport().TLSClientConfig.InsecureSkipVerify = true

	explicit := httptest.NewServer(proxy.ExplicitHandler())
	defer explicit.Close()
	proxyURL, _ := url.Parse(explicit.URL)

	client := &http.Client{
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{RootCAs: ca.Pool(), MinVersion: tls.VersionTLS12},
		},
	}

	// Agent 1 downloads an npm tarball -> MISS, populates node cache.
	resp1, err := client.Get("https://registry.npmjs.org/zod/-/zod-3.24.0.tgz")
	if err != nil {
		t.Fatalf("agent1 GET: %v", err)
	}
	body1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK || resp1.Header.Get("X-Agenthold-Cache") != "MISS" || string(body1) != "shared-npm-tarball-payload" {
		t.Fatalf("agent1 resp: status=%d cache=%q body=%q", resp1.StatusCode, resp1.Header.Get("X-Agenthold-Cache"), string(body1))
	}

	// Agent 2 downloads the exact same tarball -> HIT from shared node cache!
	curAgent.Store(agent2)
	resp2, err := client.Get("https://registry.npmjs.org/zod/-/zod-3.24.0.tgz")
	if err != nil {
		t.Fatalf("agent2 GET: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || resp2.Header.Get("X-Agenthold-Cache") != "HIT" || string(body2) != "shared-npm-tarball-payload" {
		t.Fatalf("agent2 resp: status=%d cache=%q body=%q", resp2.StatusCode, resp2.Header.Get("X-Agenthold-Cache"), string(body2))
	}
	if upstreamHits.Load() != 1 {
		t.Fatalf("expected 1 upstream hit across both agents, got %d", upstreamHits.Load())
	}
	if st := store.Stats(); st.Hits != 1 || st.Misses != 1 || st.ByEcosystem[nodecache.EcosystemJS].EntryCount != 1 {
		t.Fatalf("unexpected node cache stats: %+v", st)
	}
}

type agentFunc func(context.Context, netip.Addr) (*Agent, error)

func (f agentFunc) AgentForSource(ctx context.Context, ip netip.Addr) (*Agent, error) {
	return f(ctx, ip)
}
