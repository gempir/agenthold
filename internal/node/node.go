// Package node defines the boundary between the controller and a sandbox host.
package node

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/gempir/agenthold/internal/egress"
	"github.com/gempir/agenthold/internal/nodecache"
	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/tunnel"
)

// Node operations use values and streams so they can be transported to a remote host.
type Node interface {
	Name(ctx context.Context) (string, error)
	Create(ctx context.Context, spec sandbox.Spec) (sandbox.ID, error)
	Start(ctx context.Context, id sandbox.ID, boot sandbox.Boot) error
	Stop(ctx context.Context, id sandbox.ID) error
	Destroy(ctx context.Context, id sandbox.ID, opts sandbox.DestroyOpts) error
	Status(ctx context.Context, id sandbox.ID) (sandbox.Status, error)
	Rebuild(ctx context.Context, id sandbox.ID, spec sandbox.Spec) error
	// Clone copies the stopped sandbox src into a new sandbox for spec.AgentID
	// on the same node.
	Clone(ctx context.Context, src sandbox.ID, spec sandbox.Spec) (sandbox.ID, error)
	Attach(ctx context.Context, id sandbox.ID) error
	WaitConnected(ctx context.Context, agentID string) error
	Connected(ctx context.Context, agentID string) (bool, error)
	Disconnect(ctx context.Context, agentID string) error
	OpenStream(ctx context.Context, agentID string, open tunnel.Open) (io.ReadWriteCloser, error)
	NextIncoming(ctx context.Context) (Incoming, io.ReadWriteCloser, error)
	SetAgentConfigs(context.Context, []AgentConfig) error
	NextIntercept(context.Context) (InterceptRequest, io.ReadWriteCloser, error)
	SetTunnelToken(context.Context, string, string) error
	CACertificate(context.Context) ([]byte, error)
	Capacity(context.Context) (Capacity, error)
}

// Incoming identifies a guest-originated stream received by the controller.
type Incoming struct {
	NodeID  string
	AgentID string
	Open    tunnel.Open
}
type incomingStream struct {
	info   Incoming
	stream io.ReadWriteCloser
	done   chan struct{}
}
type ownedStream struct {
	io.ReadWriteCloser
	done chan struct{}
	once sync.Once
}

func (s *ownedStream) Close() error {
	err := s.ReadWriteCloser.Close()
	s.once.Do(func() { close(s.done) })
	return err
}

// Local owns the in-process driver, tunnel endpoint and proxy state.
type Local struct {
	driver       sandbox.Driver
	hub          *tunnel.Hub
	incoming     chan incomingStream
	proxy        *proxyDirectory
	tokensMu     sync.RWMutex
	tokens       map[string]string
	caMu         sync.RWMutex
	ca           *egress.CA
	capacityMu   sync.RWMutex
	dataDir      string
	tunnelPort   int
	layerBuilder LayerBuilder
	diskCacheMu  sync.Mutex
	diskCacheAt  time.Time
	diskAlloc    uint64
	diskPerBox   map[string]uint64
	cacheMu      sync.RWMutex
	cacheStore   *nodecache.Store
	cachePort    int
	goCacheProg  string
}

var (
	_ LayerHost = (*Local)(nil)
	_ HomeMover = (*Local)(nil)
	_ CacheHost = (*Local)(nil)

	_ sandbox.HarnessNoter = (*Local)(nil)
)

// NewLocal constructs a node around a driver and its tunnel endpoint.
func NewLocal(driver sandbox.Driver, hub *tunnel.Hub) *Local {
	proxy := &proxyDirectory{
		builders: make(map[netip.Addr]*egress.Agent),
		requests: make(chan interceptEvent),
	}
	n := &Local{driver: driver, hub: hub, incoming: make(chan incomingStream), proxy: proxy, tokens: make(map[string]string)}
	if hub != nil {
		hub.HandleIncoming(func(ctx context.Context, s *tunnel.Session, stream net.Conn, o tunnel.Open) {
			done := make(chan struct{})
			select {
			case n.incoming <- incomingStream{Incoming{AgentID: s.AgentID, Open: o}, stream, done}:
				select {
				case <-done:
				case <-ctx.Done():
					_ = stream.Close()
				}
			case <-ctx.Done():
			}
		})
	}
	return n
}

// Name implements Node.
func (n *Local) Name(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return n.driver.Name(), nil
}

// Create implements Node.
func (n *Local) Create(ctx context.Context, s sandbox.Spec) (sandbox.ID, error) {
	id, err := n.driver.Create(ctx, s)
	if err == nil {
		n.invalidateDiskCache()
	}
	return id, err
}

// Start implements Node.
func (n *Local) Start(ctx context.Context, id sandbox.ID, b sandbox.Boot) error {
	if n.tunnelPort != 0 {
		// sandboxd dials this node's tunnel endpoint, whatever the controller
		// has configured for its own.
		b.TunnelPort = n.tunnelPort
	}
	if ca := n.egressCA(); ca != nil {
		files := make(map[string][]byte, len(b.Files))
		for path, data := range b.Files {
			files[path] = append([]byte(nil), data...)
		}
		for path, data := range ca.BootFiles() {
			files[path] = append([]byte(nil), data...)
		}
		b.Files = files
	}
	if env := n.cacheBootEnv(); len(env) > 0 {
		merged := make(map[string]string, len(env)+len(b.Env))
		maps.Copy(merged, env)
		maps.Copy(merged, b.Env)
		b.Env = merged
	}
	return n.driver.Start(ctx, id, b)
}

// Stop implements Node.
func (n *Local) Stop(ctx context.Context, id sandbox.ID) error { return n.driver.Stop(ctx, id) }

// Destroy implements Node.
func (n *Local) Destroy(ctx context.Context, id sandbox.ID, o sandbox.DestroyOpts) error {
	err := n.driver.Destroy(ctx, id, o)
	if err == nil {
		n.invalidateDiskCache()
	}
	return err
}

// Status implements Node.
func (n *Local) Status(ctx context.Context, id sandbox.ID) (sandbox.Status, error) {
	return n.driver.Status(ctx, id)
}

// Rebuild implements Node.
func (n *Local) Rebuild(ctx context.Context, id sandbox.ID, s sandbox.Spec) error {
	err := n.driver.Rebuild(ctx, id, s)
	if err == nil {
		n.invalidateDiskCache()
	}
	return err
}

// Clone implements Node.
func (n *Local) Clone(ctx context.Context, src sandbox.ID, s sandbox.Spec) (sandbox.ID, error) {
	id, err := n.driver.Clone(ctx, src, s)
	if err == nil {
		n.invalidateDiskCache()
	}
	return id, err
}

// Attach implements Node.
func (n *Local) Attach(ctx context.Context, id sandbox.ID) error {
	if a, ok := n.driver.(sandbox.Attacher); ok {
		return a.Attach(ctx, id)
	}
	return ctx.Err()
}

// WaitConnected implements Node.
func (n *Local) WaitConnected(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if n.hub == nil {
		return nil
	}
	return n.hub.WaitConnected(ctx, id)
}

// Connected implements Node.
func (n *Local) Connected(ctx context.Context, id string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if n.hub == nil {
		return false, nil
	}
	s, ok := n.hub.Session(id)
	return ok && !s.Closed(), nil
}

// Disconnect implements Node.
func (n *Local) Disconnect(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if n.hub != nil {
		n.hub.Disconnect(id)
	}
	return nil
}

// OpenStream implements Node.
func (n *Local) OpenStream(ctx context.Context, id string, o tunnel.Open) (io.ReadWriteCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if n.hub == nil {
		return nil, tunnel.ErrNotConnected
	}
	s, ok := n.hub.Session(id)
	if !ok {
		return nil, tunnel.ErrNotConnected
	}
	return s.Open(ctx, o)
}

// Client constructs the controller-side sandboxd protocol client.
func Client(n Node, agentID string) *tunnel.Session {
	return tunnel.NewClient(agentID, func(ctx context.Context, o tunnel.Open) (io.ReadWriteCloser, error) {
		stream, err := n.OpenStream(ctx, agentID, o)
		if err == nil && stream == nil {
			return nil, errors.New("node returned a nil stream")
		}
		return stream, err
	})
}

// NextIncoming implements Node.
func (n *Local) NextIncoming(ctx context.Context) (Incoming, io.ReadWriteCloser, error) {
	select {
	case event := <-n.incoming:
		return event.info, &ownedStream{ReadWriteCloser: event.stream, done: event.done}, nil
	case <-ctx.Done():
		return Incoming{}, nil, ctx.Err()
	}
}

// HarnessInstalling implements sandbox.HarnessNoter, for drivers that do.
func (n *Local) HarnessInstalling(ctx context.Context, id sandbox.ID) error {
	if h, ok := n.driver.(sandbox.HarnessNoter); ok {
		return h.HarnessInstalling(ctx, id)
	}
	return ctx.Err()
}

// HarnessInstalled implements sandbox.HarnessNoter, for drivers that do.
func (n *Local) HarnessInstalled(ctx context.Context, id sandbox.ID, pages sandbox.HarnessPages) error {
	if h, ok := n.driver.(sandbox.HarnessNoter); ok {
		return h.HarnessInstalled(ctx, id, pages)
	}
	return ctx.Err()
}

// SetTunnelToken authorizes a boot token hash, or removes it when hash is empty.
func (n *Local) SetTunnelToken(ctx context.Context, id, hash string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	n.tokensMu.Lock()
	defer n.tokensMu.Unlock()
	if hash == "" {
		delete(n.tokens, id)
	} else {
		n.tokens[id] = hash
	}
	return nil
}

// AuthenticateTunnel validates sandboxd at the node without a controller callback.
func (n *Local) AuthenticateTunnel(ctx context.Context, id, token string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	n.tokensMu.RLock()
	hash := n.tokens[id]
	n.tokensMu.RUnlock()
	sum := sha256.Sum256([]byte(token))
	actual := hex.EncodeToString(sum[:])
	if hash == "" || subtle.ConstantTimeCompare([]byte(hash), []byte(actual)) != 1 {
		return errors.New("invalid boot token")
	}
	return nil
}

// SetCA configures the node's egress CA. Sandboxes started before a CA is
// set do not trust the proxy.
func (n *Local) SetCA(ca *egress.CA) {
	n.caMu.Lock()
	defer n.caMu.Unlock()
	n.ca = ca
}

func (n *Local) egressCA() *egress.CA {
	n.caMu.RLock()
	defer n.caMu.RUnlock()
	return n.ca
}

// CACertificate implements Node.
func (n *Local) CACertificate(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ca := n.egressCA()
	if ca == nil {
		return nil, errors.New("egress CA unavailable")
	}
	return append([]byte(nil), ca.CertPEM()...), nil
}

// Capacity reports logical CPUs, currently available host memory and disk and
// the host's total memory.
// DiskBytes is space available to an unprivileged user on the data filesystem.
type Capacity struct {
	// Arch is the host CPU architecture (runtime.GOARCH: "arm64" or "amd64").
	Arch        string `json:",omitempty"`
	CPUs        int
	MemoryBytes uint64
	DiskBytes   uint64
	// MemoryTotalBytes is the host's installed memory (zero when the node does
	// not report it, as nodes of earlier releases do not).
	MemoryTotalBytes uint64 `json:",omitempty"`
	// CPUBusyTicks and CPUTotalTicks are cumulative aggregate CPU ticks from
	// /proc/stat (zero when unsupported or omitted by older nodes).
	CPUBusyTicks  uint64 `json:",omitempty"`
	CPUTotalTicks uint64 `json:",omitempty"`
	// DiskAllocatedBytes is the disk the machines' files on the node occupy
	// (zero when the driver does not account for it).
	DiskAllocatedBytes uint64 `json:",omitempty"`
	// SandboxDiskBytes is the disk each sandbox's files occupy, by sandbox
	// id (nil when the driver does not account for it).
	SandboxDiskBytes map[string]uint64 `json:",omitempty"`
	// NewSandboxDiskBytes is the size of a new machine's disks: the space it
	// can grow to take (zero when the driver does not tell).
	NewSandboxDiskBytes uint64 `json:",omitempty"`
	// Cache reports the node's shared cache budget, usage, and hit/miss stats.
	Cache *nodecache.Stats `json:",omitempty"`
}

// CacheHost is implemented by nodes (Local and Remote) that manage a shared
// node-local artifact and build cache.
type CacheHost interface {
	CacheStats(ctx context.Context) (nodecache.Stats, error)
	ClearCache(ctx context.Context, ecosystem string) (nodecache.ClearResult, error)
}

// ErrCacheUnsupported is returned when a node does not support shared caches.
var ErrCacheUnsupported = errors.New("this node does not support shared caches")

// SetCache attaches the node-local shared cache store and its direct HTTP
// endpoint port (used for Go GOCACHEPROG and uv Python standalone mirror).
func (n *Local) SetCache(store *nodecache.Store, port int, goCacheProg string) {
	n.cacheMu.Lock()
	defer n.cacheMu.Unlock()
	n.cacheStore = store
	n.cachePort = port
	n.goCacheProg = goCacheProg
}

func (n *Local) cacheBootEnv() map[string]string {
	n.cacheMu.RLock()
	store := n.cacheStore
	port := n.cachePort
	goProg := n.goCacheProg
	n.cacheMu.RUnlock()
	if store == nil || !store.Enabled() || port <= 0 {
		return nil
	}
	baseURL := "http://" + sandbox.ServerPlaceholder + ":" + strconv.Itoa(port)
	env := map[string]string{
		"AGENTHOLD_CACHE_URL":      baseURL,
		"UV_NATIVE_TLS":            "true",
		"UV_PYTHON_INSTALL_MIRROR": baseURL + "/v1/mirror/python-build-standalone",
	}
	if goProg != "" {
		env["GOCACHEPROG"] = goProg
	}
	return env
}

// CacheStats implements CacheHost.
func (n *Local) CacheStats(ctx context.Context) (nodecache.Stats, error) {
	if err := ctx.Err(); err != nil {
		return nodecache.Stats{}, err
	}
	n.cacheMu.RLock()
	store := n.cacheStore
	n.cacheMu.RUnlock()
	if store == nil {
		return nodecache.Stats{}, nil
	}
	return store.Stats(), nil
}

// ClearCache implements CacheHost.
func (n *Local) ClearCache(ctx context.Context, ecosystem string) (nodecache.ClearResult, error) {
	if err := ctx.Err(); err != nil {
		return nodecache.ClearResult{}, err
	}
	n.cacheMu.RLock()
	store := n.cacheStore
	n.cacheMu.RUnlock()
	if store == nil {
		return nodecache.ClearResult{}, nil
	}
	return store.Clear(ecosystem), nil
}

// minFreeDisk is the free disk a node needs to take a new machine when it
// does not tell how large one's disks are.
const minFreeDisk = 1 << 30

// DiskNeeded is the free disk the node needs to take a new machine: room for
// one machine to fill its disks. Machines start nearly empty (their disks are
// sparse), so a node takes more than this adds up to; it only keeps a nearly
// full node from taking machines that would run out of disk at once.
func (c Capacity) DiskNeeded() uint64 {
	if c.NewSandboxDiskBytes > 0 {
		return c.NewSandboxDiskBytes
	}
	return minFreeDisk
}

// FitsDisk reports whether the node has DiskNeeded free.
func (c Capacity) FitsDisk() bool { return c.DiskBytes >= c.DiskNeeded() }

// SetTunnelPort sets the port of this node's tunnel endpoint, used in every
// boot configuration. Configure it before starting sandboxes.
func (n *Local) SetTunnelPort(port int) { n.tunnelPort = port }

// SetLayerBuilder configures how this node builds custom image layers.
func (n *Local) SetLayerBuilder(b LayerBuilder) { n.layerBuilder = b }

// SetDataDir selects the filesystem whose available disk space is reported.
// Configure it before reporting capacity; it must already exist.
func (n *Local) SetDataDir(path string) {
	n.capacityMu.Lock()
	defer n.capacityMu.Unlock()
	n.dataDir = path
}

func (n *Local) layerStore() (*LayerStore, error) {
	n.capacityMu.RLock()
	dir := n.dataDir
	n.capacityMu.RUnlock()
	if dir == "" {
		return nil, errors.New("node data directory is not configured")
	}
	return NewLayerStore(dir), nil
}

// HasLayer implements LayerHost.
func (n *Local) HasLayer(ctx context.Context, ref, sha string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	ls, err := n.layerStore()
	if err != nil {
		return false, err
	}
	return ls.HasLayer(ref, sha)
}

// PutLayer implements LayerHost.
func (n *Local) PutLayer(ctx context.Context, meta LayerArtifact, zstdStream io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ls, err := n.layerStore()
	if err != nil {
		return err
	}
	return ls.InstallFromZstd(meta, zstdStream)
}

// BuildLayer implements LayerHost.
func (n *Local) BuildLayer(ctx context.Context, req LayerBuildRequest, onLog func(line string)) (LayerBuildResult, io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return LayerBuildResult{}, nil, err
	}
	if n.layerBuilder == nil {
		return LayerBuildResult{}, nil, errors.New("image building is not configured on this node")
	}
	return n.layerBuilder(ctx, req, onLog)
}

const diskCacheTTL = 30 * time.Second

func (n *Local) invalidateDiskCache() {
	n.diskCacheMu.Lock()
	n.diskCacheAt = time.Time{}
	n.diskCacheMu.Unlock()
}

func (n *Local) diskAccounting(ctx context.Context, a sandbox.DiskAccounter) (uint64, map[string]uint64) {
	n.diskCacheMu.Lock()
	if !n.diskCacheAt.IsZero() && time.Since(n.diskCacheAt) < diskCacheTTL {
		alloc := n.diskAlloc
		per := maps.Clone(n.diskPerBox)
		n.diskCacheMu.Unlock()
		return alloc, per
	}
	n.diskCacheMu.Unlock()

	per, err := a.SandboxDiskBytes(ctx)
	if err != nil {
		alloc, _ := a.AllocatedDiskBytes(ctx)
		return alloc, nil
	}
	out := make(map[string]uint64, len(per))
	var total uint64
	for id, b := range per {
		out[string(id)] = b
		total += b
	}
	n.diskCacheMu.Lock()
	n.diskAlloc = total
	n.diskPerBox = out
	n.diskCacheAt = time.Now()
	cp := maps.Clone(out)
	n.diskCacheMu.Unlock()
	return total, cp
}

// Capacity implements Node.
func (n *Local) Capacity(ctx context.Context) (Capacity, error) {
	if err := ctx.Err(); err != nil {
		return Capacity{}, err
	}
	n.capacityMu.RLock()
	dir := n.dataDir
	n.capacityMu.RUnlock()
	if dir == "" {
		return Capacity{}, errors.New("node data directory is not configured")
	}
	c, err := hostCapacity(ctx, dir)
	if err != nil {
		return c, err
	}
	if c.Arch == "" {
		c.Arch = runtime.GOARCH
	}
	if z, ok := n.driver.(sandbox.DiskSizer); ok {
		c.NewSandboxDiskBytes = z.NewSandboxDiskBytes()
	}
	if a, ok := n.driver.(sandbox.DiskAccounter); ok {
		// Single-pass cached disk accounting: PressureMonitor polls Capacity
		// every 5s, so avoid re-walking agents/ twice on every poll.
		c.DiskAllocatedBytes, c.SandboxDiskBytes = n.diskAccounting(ctx, a)
	}
	n.cacheMu.RLock()
	cs := n.cacheStore
	n.cacheMu.RUnlock()
	if cs != nil {
		st := cs.Stats()
		c.Cache = &st
	}
	return c, nil
}

// HomeMover is implemented by nodes (Local and Remote) whose driver can move
// a sandbox's home disk to another node (see sandbox.HomeMover).
type HomeMover interface {
	ExportHome(ctx context.Context, id sandbox.ID) (sandbox.HomeExport, io.ReadCloser, error)
	ImportHome(ctx context.Context, spec sandbox.Spec, meta sandbox.HomeExport, r io.Reader, progress func(int64)) (sandbox.ID, error)
}

// ErrMoveUnsupported is returned when a node's driver cannot move machines.
var ErrMoveUnsupported = errors.New("this node's driver cannot move machines")

// ExportHome implements HomeMover.
func (n *Local) ExportHome(ctx context.Context, id sandbox.ID) (sandbox.HomeExport, io.ReadCloser, error) {
	hm, ok := n.driver.(sandbox.HomeMover)
	if !ok {
		return sandbox.HomeExport{}, nil, ErrMoveUnsupported
	}
	return hm.ExportHome(ctx, id)
}

// ImportHome implements HomeMover.
func (n *Local) ImportHome(ctx context.Context, s sandbox.Spec, meta sandbox.HomeExport, r io.Reader, progress func(int64)) (sandbox.ID, error) {
	hm, ok := n.driver.(sandbox.HomeMover)
	if !ok {
		return "", ErrMoveUnsupported
	}
	return hm.ImportHome(ctx, s, meta, r, progress)
}
