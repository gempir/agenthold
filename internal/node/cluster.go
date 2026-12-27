package node

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gempir/agenthold/internal/egress"
	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/node/enrollment"
	"github.com/gempir/agenthold/internal/nodecache"
	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
	"github.com/gempir/agenthold/internal/tunnel"
	"github.com/gempir/agenthold/internal/version"
)

// LocalID is the node id of the controller's built-in node.
const LocalID = sandbox.LocalNodeID

// ErrNodeInUse is returned when removing a node that still hosts agents.
var ErrNodeInUse = errors.New("the node still hosts agents")

// Info is the controller's view of one node.
type Info struct {
	ID        string
	Name      string
	Local     bool
	Connected bool
	Capacity  Capacity
	LastSeen  time.Time
	Agents    int
	// Version is the agenthold release the node announced when it last
	// connected, empty when unknown (nodes of earlier releases do not say).
	Version string
	// Arch is the node's CPU architecture ("arm64", "amd64"), empty until reported.
	Arch string
	// SandboxDisk is the disk each machine's files occupy on the node, by
	// sandbox (driver) id, as of the last capacity report while connected.
	SandboxDisk map[string]uint64
	// Cache is the node's shared cache budget, usage, and hit/miss stats.
	Cache *nodecache.Stats
}

// JoinToken is a newly created join token. Token is shown once.
type JoinToken struct {
	Token     string
	ExpiresAt time.Time
}

type unreachableError struct{ name string }

func (e unreachableError) Error() string {
	return fmt.Sprintf("node %s is offline; its agents are unreachable until it reconnects", e.name)
}
func (unreachableError) Is(target error) bool { return target == sandbox.ErrUnreachable }

// ClusterConfig configures a Cluster.
type ClusterConfig struct {
	Store *store.Store
	// Local is the built-in node, nil when this host does not run VMs.
	Local     Node
	LocalName string
	// CA is pushed to every edge node for TLS interception.
	CA *egress.CA
	// Endpoint (host:port) and Fingerprint of the node listener, embedded in
	// join tokens. An empty Endpoint disables join tokens.
	Endpoint    string
	Fingerprint string
	// HeartbeatInterval is how often capacity is refreshed. Default 30s.
	HeartbeatInterval time.Duration
	Log               *slog.Logger
}

// Cluster is the controller's Node: it routes every operation to the node an
// agent was placed on, places new agents, and fans in node-originated
// streams. Edge nodes attach through Serve after enrollment authenticated them.
type Cluster struct {
	cfg ClusterConfig
	log *slog.Logger
	now func() time.Time

	membership sync.Mutex // serializes connection publication, offline writes and removal without holding mu across SQL
	mu         sync.Mutex
	remotes    map[string]*Remote
	disk       map[string]map[string]uint64 // node id -> sandbox id -> bytes
	cache      map[string]*nodecache.Stats  // node id -> last reported cache stats
	onConnect  []func(ctx context.Context, nodeID string)
	incoming   chan incomingItem
	intercepts chan interceptItem
}

type incomingItem struct {
	info   Incoming
	stream io.ReadWriteCloser
}

type interceptItem struct {
	info   InterceptRequest
	stream io.ReadWriteCloser
}

var (
	_ Node                 = (*Cluster)(nil)
	_ sandbox.Placer       = (*Cluster)(nil)
	_ sandbox.NodePlacer   = (*Cluster)(nil)
	_ sandbox.Reachability = (*Cluster)(nil)
	_ sandbox.Mover        = (*Cluster)(nil)
	_ enrollment.Registry  = (*Cluster)(nil)
)

// NewCluster records the local node (or forgets an unused one) and starts
// background work that ends with ctx.
func NewCluster(ctx context.Context, cfg ClusterConfig) (*Cluster, error) {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.HeartbeatInterval == 0 {
		cfg.HeartbeatInterval = 30 * time.Second
	}
	if cfg.LocalName == "" {
		cfg.LocalName = LocalID
	}
	c := &Cluster{
		cfg: cfg, log: cfg.Log, now: time.Now, remotes: map[string]*Remote{},
		incoming: make(chan incomingItem), intercepts: make(chan interceptItem),
	}
	st := cfg.Store
	if err := st.SetRemoteNodesOffline(ctx); err != nil {
		return nil, err
	}
	if cfg.Local != nil {
		if err := st.UpsertLocalNode(ctx, db.UpsertLocalNodeParams{Name: cfg.LocalName, Now: c.now().Unix()}); err != nil {
			return nil, err
		}
		c.pump(ctx, LocalID, cfg.Local)
	} else {
		n, err := st.CountNodeSandboxes(ctx, LocalID)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			if err := st.DeleteNode(ctx, LocalID); err != nil {
				return nil, err
			}
		} else if err := st.SetNodeState(ctx, db.SetNodeStateParams{State: "offline", ID: LocalID}); err != nil {
			return nil, err
		}
	}
	go c.heartbeat(ctx)
	return c, nil
}

// OnConnect registers fn to run (in its own goroutine) every time an edge node
// connects, after the egress CA was pushed: push its config, reconcile.
func (c *Cluster) OnConnect(fn func(ctx context.Context, nodeID string)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onConnect = append(c.onConnect, fn)
}

// pump forwards a node's incoming and intercept streams until it disconnects,
// stamping the authenticated nodeID onto every incoming stream.
func (c *Cluster) pump(ctx context.Context, nodeID string, n Node) {
	go func() {
		for {
			info, s, err := n.NextIncoming(ctx)
			if err != nil {
				return
			}
			info.NodeID = nodeID
			select {
			case c.incoming <- incomingItem{info, s}:
			case <-ctx.Done():
				_ = s.Close()
				return
			}
		}
	}()
	go func() {
		for {
			info, s, err := n.NextIntercept(ctx)
			if err != nil {
				return
			}
			select {
			case c.intercepts <- interceptItem{info, s}:
			case <-ctx.Done():
				_ = s.Close()
				return
			}
		}
	}()
}

// ServePeer is Serve for a peer enrollment authenticated: it also records the
// agenthold version the node announced.
func (c *Cluster) ServePeer(ctx context.Context, p enrollment.Peer, conn net.Conn) {
	// An empty version (a node of an earlier release) clears what was known.
	if err := c.cfg.Store.SetNodeVersion(ctx, db.SetNodeVersionParams{Version: p.Version, ID: p.ID}); err != nil {
		c.log.Warn("record node version", "node", p.ID, "err", err)
	}
	c.Serve(ctx, p.ID, conn)
}

// Serve runs an authenticated edge node connection until it breaks or ctx
// ends. A newer connection from the same node replaces an older one.
func (c *Cluster) Serve(ctx context.Context, nodeID string, conn net.Conn) {
	r, err := AcceptRemote(ctx, conn)
	if err != nil {
		_ = conn.Close()
		return
	}
	defer r.Close()
	setup, cancel := context.WithTimeout(ctx, 30*time.Second)
	if c.cfg.CA != nil {
		err = r.SetEgressCA(setup, c.cfg.CA.CertPEM(), c.cfg.CA.KeyPEM())
	}
	cancel()
	if err != nil {
		c.log.Warn("node setup failed", "node", nodeID, "err", err)
		return
	}
	c.membership.Lock()
	if _, err := c.cfg.Store.GetNode(ctx, nodeID); err != nil {
		c.membership.Unlock()
		c.log.Warn("node unavailable after setup", "node", nodeID, "err", err)
		return
	}
	c.mu.Lock()
	old := c.remotes[nodeID]
	c.remotes[nodeID] = r
	hooks := slices.Clone(c.onConnect)
	c.mu.Unlock()
	_ = c.cfg.Store.SetNodeState(ctx, db.SetNodeStateParams{State: "online", LastSeenAt: c.now().Unix(), ID: nodeID})
	c.membership.Unlock()
	if old != nil {
		_ = old.Close()
	}
	c.pump(ctx, nodeID, r)

	c.refresh(ctx, nodeID, r)
	c.log.Info("node connected", "node", nodeID, "remote", conn.RemoteAddr().String())
	for _, fn := range hooks {
		go fn(ctx, nodeID)
	}
	select {
	case <-r.Done():
	case <-ctx.Done():
	}
	c.membership.Lock()
	defer c.membership.Unlock()
	c.mu.Lock()
	current := c.remotes[nodeID] == r
	if current {
		delete(c.remotes, nodeID)
	}
	c.mu.Unlock()
	if current {
		bg, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.cfg.Store.SetNodeState(bg, db.SetNodeStateParams{State: "offline", LastSeenAt: c.now().Unix(), ID: nodeID})
		c.log.Warn("node disconnected", "node", nodeID)
	}
}

func (c *Cluster) remote(nodeID string) *Remote {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.remotes[nodeID]
}

// connected returns the reachable nodes by id.
func (c *Cluster) connected() map[string]Node {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]Node, len(c.remotes)+1)
	for id, r := range c.remotes {
		out[id] = r
	}
	if c.cfg.Local != nil {
		out[LocalID] = c.cfg.Local
	}
	return out
}

// NodeIDs returns the ids of all currently reachable nodes (local and connected remotes).
func (c *Cluster) NodeIDs() []string {
	nodes := c.connected()
	ids := make([]string, 0, len(nodes))
	for id := range nodes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// NodeCapacity queries the live capacity of nodeID (empty or LocalID for the built-in node).
func (c *Cluster) NodeCapacity(ctx context.Context, nodeID string) (Capacity, error) {
	n, err := c.byNode(ctx, nodeID)
	if err != nil {
		return Capacity{}, err
	}
	return n.Capacity(ctx)
}

func (c *Cluster) heartbeat(ctx context.Context) {
	t := time.NewTicker(c.cfg.HeartbeatInterval)
	defer t.Stop()
	for {
		for id, n := range c.connected() {
			c.refresh(ctx, id, n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// refresh records a node's capacity and that it was seen.
func (c *Cluster) refresh(ctx context.Context, nodeID string, n Node) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	capacity, err := n.Capacity(cctx)
	if err != nil {
		c.log.Debug("node capacity", "node", nodeID, "err", err)
		return
	}
	_ = c.cfg.Store.SetNodeCapacity(ctx, db.SetNodeCapacityParams{
		Cpus: int64(capacity.CPUs), MemoryBytes: clampInt64(capacity.MemoryBytes), DiskBytes: clampInt64(capacity.DiskBytes),
		MemoryTotalBytes: clampInt64(capacity.MemoryTotalBytes), DiskAllocatedBytes: clampInt64(capacity.DiskAllocatedBytes),
		LastSeenAt: c.now().Unix(), ID: nodeID,
	})
	if capacity.Arch != "" {
		_ = c.cfg.Store.SetNodeArch(ctx, db.SetNodeArchParams{Arch: capacity.Arch, ID: nodeID})
	}
	if capacity.SandboxDiskBytes != nil {
		c.mu.Lock()
		if c.disk == nil {
			c.disk = map[string]map[string]uint64{}
		}
		c.disk[nodeID] = capacity.SandboxDiskBytes
		c.mu.Unlock()
	}
	if capacity.Cache != nil {
		st := *capacity.Cache
		c.mu.Lock()
		if c.cache == nil {
			c.cache = map[string]*nodecache.Stats{}
		}
		c.cache[nodeID] = &st
		c.mu.Unlock()
	}
}

func clampInt64(v uint64) int64 {
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}

func (c *Cluster) byNode(ctx context.Context, nodeID string) (Node, error) {
	if nodeID == "" || nodeID == LocalID {
		if c.cfg.Local != nil {
			return c.cfg.Local, nil
		}
		return nil, unreachableError{"local"}
	}
	if r := c.remote(nodeID); r != nil {
		return r, nil
	}
	name := nodeID
	if n, err := c.cfg.Store.GetNode(ctx, nodeID); err == nil {
		name = n.Name
	}
	return nil, unreachableError{name}
}

func (c *Cluster) forAgent(ctx context.Context, agentID string) (Node, error) {
	sb, err := c.cfg.Store.GetSandbox(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, sandbox.ErrNotFound
	} else if err != nil {
		return nil, err
	}
	return c.byNode(ctx, sb.NodeID)
}

func (c *Cluster) forSandbox(ctx context.Context, sid sandbox.ID) (Node, error) {
	sb, err := c.cfg.Store.GetSandboxByDriverID(ctx, string(sid))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, sandbox.ErrNotFound
	} else if err != nil {
		return nil, err
	}
	return c.byNode(ctx, sb.NodeID)
}

// Reachable implements sandbox.Reachability.
func (c *Cluster) Reachable(ctx context.Context, agentID string) error {
	_, err := c.forAgent(ctx, agentID)
	return err
}

// Place implements sandbox.Placer: the connected node with the most available
// memory (then disk) gets the agent. Nodes that cannot report capacity are
// skipped.
func (c *Cluster) Place(ctx context.Context) (sandbox.Placement, error) {
	type candidate struct {
		id  string
		n   Node
		cap Capacity
	}
	nodes := c.connected()
	results := make(chan *candidate, len(nodes))
	for id, n := range nodes {
		go func() {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			capacity, err := n.Capacity(cctx)
			if err != nil {
				c.log.Warn("placement: node capacity", "node", id, "err", err)
				results <- nil
				return
			}
			results <- &candidate{id, n, capacity}
		}()
	}
	var all []candidate
	for range nodes {
		if r := <-results; r != nil {
			all = append(all, *r)
		}
	}
	if len(all) == 0 {
		return sandbox.Placement{}, fmt.Errorf("%w: connect an edge node or run the controller on a host with /dev/kvm", sandbox.ErrNoCapacity)
	}
	fit := slices.DeleteFunc(slices.Clone(all), func(c candidate) bool { return !c.cap.FitsDisk() })
	if len(fit) == 0 {
		return sandbox.Placement{}, fmt.Errorf("%w: %s", sandbox.ErrNoCapacity, noDiskMsg(all[0].cap))
	}
	best := slices.MaxFunc(fit, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(a.cap.MemoryBytes, b.cap.MemoryBytes), cmp.Compare(a.cap.DiskBytes, b.cap.DiskBytes), cmp.Compare(b.id, a.id))
	})
	name, err := best.n.Name(ctx)
	if err != nil {
		return sandbox.Placement{}, err
	}
	return sandbox.Placement{NodeID: best.id, Driver: name}, nil
}

// noDiskMsg explains that no node has the free disk a new machine needs.
func noDiskMsg(c Capacity) string {
	return fmt.Sprintf("no node has the %d GiB of free disk a new machine needs; free disk on a node (delete machines or clean up their storage) or connect another", (c.DiskNeeded()+(1<<30)-1)>>30)
}

// PlaceOn implements sandbox.NodePlacer: the agent goes to the node req names
// (or the best node matching req.AllowedArches when NodeID is empty), or the
// request fails with a reason a user can act on.
func (c *Cluster) PlaceOn(ctx context.Context, req sandbox.PlaceRequest) (sandbox.Placement, error) {
	forRequest := func(capacity Capacity) Capacity {
		// Only drivers that report disk sizes provision disks of a specified size.
		if req.DiskGB > 0 && capacity.NewSandboxDiskBytes > 0 {
			capacity.NewSandboxDiskBytes = uint64(req.DiskGB) << 30
		}
		return capacity
	}
	if req.NodeID == "" {
		type candidate struct {
			id  string
			n   Node
			cap Capacity
		}
		nodes := c.connected()
		results := make(chan *candidate, len(nodes))
		for id, n := range nodes {
			go func() {
				cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				capacity, err := n.Capacity(cctx)
				if err != nil {
					c.log.Warn("placement: node capacity", "node", id, "err", err)
					results <- nil
					return
				}
				results <- &candidate{id, n, capacity}
			}()
		}
		var all []candidate
		for range nodes {
			if r := <-results; r != nil {
				if len(req.AllowedArches) > 0 && !slices.Contains(req.AllowedArches, r.cap.Arch) {
					continue
				}
				r.cap = forRequest(r.cap)
				all = append(all, *r)
			}
		}
		if len(all) == 0 {
			if len(req.AllowedArches) > 0 {
				return sandbox.Placement{}, &sandbox.NodeUnavailableError{Msg: fmt.Sprintf("no connected node matches the image's built architectures (%s)", strings.Join(req.AllowedArches, ", "))}
			}
			return sandbox.Placement{}, fmt.Errorf("%w: connect an edge node or run the controller on a host with /dev/kvm", sandbox.ErrNoCapacity)
		}
		fit := slices.DeleteFunc(slices.Clone(all), func(c candidate) bool { return !c.cap.FitsDisk() })
		if len(fit) == 0 {
			if len(req.AllowedArches) == 0 {
				return sandbox.Placement{}, fmt.Errorf("%w: %s", sandbox.ErrNoCapacity, noDiskMsg(all[0].cap))
			}
			return sandbox.Placement{}, &sandbox.NodeUnavailableError{Msg: noDiskMsg(all[0].cap)}
		}
		best := slices.MaxFunc(fit, func(a, b candidate) int {
			return cmp.Or(cmp.Compare(a.cap.MemoryBytes, b.cap.MemoryBytes), cmp.Compare(a.cap.DiskBytes, b.cap.DiskBytes), cmp.Compare(b.id, a.id))
		})
		name, err := best.n.Name(ctx)
		if err != nil {
			return sandbox.Placement{}, err
		}
		return sandbox.Placement{NodeID: best.id, Driver: name}, nil
	}
	row, err := c.cfg.Store.GetNode(ctx, req.NodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return sandbox.Placement{}, fmt.Errorf("%w %q", sandbox.ErrUnknownNode, req.NodeID)
	} else if err != nil {
		return sandbox.Placement{}, err
	}
	n, ok := c.connected()[req.NodeID]
	if !ok {
		return sandbox.Placement{}, &sandbox.NodeUnavailableError{Msg: fmt.Sprintf("node %s is offline; choose another node or wait until it reconnects", row.Name)}
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	capacity, err := n.Capacity(cctx)
	if err != nil {
		return sandbox.Placement{}, &sandbox.NodeUnavailableError{Msg: fmt.Sprintf("node %s could not report its capacity: %v", row.Name, err)}
	}
	if len(req.AllowedArches) > 0 && !slices.Contains(req.AllowedArches, capacity.Arch) {
		return sandbox.Placement{}, &sandbox.NodeUnavailableError{Msg: fmt.Sprintf(
			"node %s (%s) has no ready build for this image (available: %s)",
			row.Name, capacity.Arch, strings.Join(req.AllowedArches, ", "))}
	}
	capacity = forRequest(capacity)
	if !capacity.FitsDisk() {
		return sandbox.Placement{}, &sandbox.NodeUnavailableError{Msg: fmt.Sprintf(
			"node %s has %d GiB of free disk, a new machine needs %d GiB; choose another node or free disk on it",
			row.Name, capacity.DiskBytes>>30, (capacity.DiskNeeded()+(1<<30)-1)>>30)}
	}
	if need := uint64(max(req.MemoryMB, 0)) << 20; capacity.MemoryBytes < need {
		return sandbox.Placement{}, &sandbox.NodeUnavailableError{Msg: fmt.Sprintf(
			"node %s has %d MB of memory available, the agent needs %d MB; choose another node or a smaller agent",
			row.Name, capacity.MemoryBytes>>20, req.MemoryMB)}
	}
	name, err := n.Name(ctx)
	if err != nil {
		return sandbox.Placement{}, err
	}
	return sandbox.Placement{NodeID: req.NodeID, Driver: name}, nil
}

// ConnectedNode describes a live node available for image builds or layer sync.
type ConnectedNode struct {
	ID          string
	Arch        string
	MemoryBytes uint64
	Host        LayerHost
}

// LayerHost returns the LayerHost for nodeID (empty or "local" selects the
// built-in node).
func (c *Cluster) LayerHost(ctx context.Context, nodeID string) (LayerHost, string, error) {
	n, err := c.byNode(ctx, nodeID)
	if err != nil {
		return nil, "", err
	}
	lh, ok := n.(LayerHost)
	if !ok {
		return nil, "", errors.New("node does not support custom image layers")
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cap, err := n.Capacity(cctx)
	arch := cap.Arch
	if err != nil || arch == "" {
		if nodeID == "" || nodeID == LocalID {
			arch = runtime.GOARCH
		} else if row, rerr := c.cfg.Store.GetNode(ctx, nodeID); rerr == nil {
			arch = row.Arch
		}
	}
	return lh, arch, nil
}

// ConnectedLayerHosts returns all currently connected nodes that support
// building/hosting custom layers, with their live architecture and memory.
func (c *Cluster) ConnectedLayerHosts(ctx context.Context) []ConnectedNode {
	nodes := c.connected()
	out := make([]ConnectedNode, 0, len(nodes))
	for id, n := range nodes {
		lh, ok := n.(LayerHost)
		if !ok {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		cap, err := n.Capacity(cctx)
		cancel()
		arch := cap.Arch
		if err != nil || arch == "" {
			if id == LocalID {
				arch = runtime.GOARCH
			} else if row, rerr := c.cfg.Store.GetNode(ctx, id); rerr == nil {
				arch = row.Arch
			}
		}
		if arch == "" {
			continue
		}
		out = append(out, ConnectedNode{ID: id, Arch: arch, MemoryBytes: cap.MemoryBytes, Host: lh})
	}
	slices.SortFunc(out, func(a, b ConnectedNode) int {
		return cmp.Or(cmp.Compare(b.MemoryBytes, a.MemoryBytes), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// Nodes lists every registered node with its live connection state.
func (c *Cluster) Nodes(ctx context.Context) ([]Info, error) {
	rows, err := c.cfg.Store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	sbs, err := c.cfg.Store.ListSandboxes(ctx)
	if err != nil {
		return nil, err
	}
	agents := map[string]int{}
	for _, sb := range sbs {
		nodeID := sb.NodeID
		if nodeID == "" {
			nodeID = LocalID
		}
		agents[nodeID]++
	}
	live := c.connected()
	// Fetch live cache stats concurrently from connected nodes (short timeout so
	// a slow edge node never stalls GET /nodes) and fall back to last heartbeat.
	liveCache := make(map[string]*nodecache.Stats, len(live))
	var cacheMu sync.Mutex
	var wg sync.WaitGroup
	for id, n := range live {
		ch, ok := n.(CacheHost)
		if !ok {
			continue
		}
		wg.Add(1)
		go func(nodeID string, host CacheHost) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if st, err := host.CacheStats(cctx); err == nil {
				stCopy := st
				cacheMu.Lock()
				liveCache[nodeID] = &stCopy
				cacheMu.Unlock()
			}
		}(id, ch)
	}
	wg.Wait()

	c.mu.Lock()
	disk := make(map[string]map[string]uint64, len(c.disk))
	for id, m := range c.disk {
		disk[id] = m // replaced, never mutated, by refresh
	}
	if c.cache == nil && len(liveCache) > 0 {
		c.cache = map[string]*nodecache.Stats{}
	}
	for id, st := range liveCache {
		c.cache[id] = st
	}
	cacheSnap := make(map[string]*nodecache.Stats, len(c.cache))
	for id, st := range c.cache {
		if st != nil {
			cp := *st
			cacheSnap[id] = &cp
		}
	}
	c.mu.Unlock()
	out := make([]Info, 0, len(rows))
	for _, r := range rows {
		_, connected := live[r.ID]
		info := Info{
			ID: r.ID, Name: r.Name, Local: r.ID == LocalID, Connected: connected, Agents: agents[r.ID],
			Capacity: Capacity{
				CPUs: int(r.Cpus), MemoryBytes: uint64(max(r.MemoryBytes, 0)), DiskBytes: uint64(max(r.DiskBytes, 0)),
				MemoryTotalBytes: uint64(max(r.MemoryTotalBytes, 0)), DiskAllocatedBytes: uint64(max(r.DiskAllocatedBytes, 0)),
			},
			Version:     r.Version,
			Arch:        r.Arch,
			SandboxDisk: disk[r.ID],
			Cache:       cacheSnap[r.ID],
		}
		if r.LastSeenAt > 0 {
			info.LastSeen = time.Unix(r.LastSeenAt, 0).UTC()
		}
		if info.Local {
			info.Version = version.Version
			if info.Arch == "" {
				info.Arch = runtime.GOARCH
			}
		}
		out = append(out, info)
	}
	return out, nil
}

// CreateJoinToken issues a single-use token valid for ttl. A non-empty name
// overrides the name the node proposes when it joins.
func (c *Cluster) CreateJoinToken(ctx context.Context, createdBy, name string, ttl time.Duration) (JoinToken, error) {
	if c.cfg.Endpoint == "" {
		return JoinToken{}, errors.New("edge nodes are disabled on this controller (nodes.listen is off)")
	}
	tok, err := enrollment.NewToken(c.cfg.Endpoint, c.cfg.Fingerprint)
	if err != nil {
		return JoinToken{}, err
	}
	now := c.now()
	expires := now.Add(ttl)
	if err := c.cfg.Store.DeleteStaleNodeJoinTokens(ctx, now.Unix()); err != nil {
		return JoinToken{}, err
	}
	if err := c.cfg.Store.CreateNodeJoinToken(ctx, db.CreateNodeJoinTokenParams{
		TokenHash: enrollment.HashSecret(tok.Secret), Name: name, CreatedBy: createdBy,
		CreatedAt: now.Unix(), ExpiresAt: expires.Unix(),
	}); err != nil {
		return JoinToken{}, err
	}
	return JoinToken{Token: tok.String(), ExpiresAt: expires.UTC()}, nil
}

// Join implements enrollment.Registry.
func (c *Cluster) Join(ctx context.Context, secretHash, fingerprint, name string) (enrollment.Peer, error) {
	var peer enrollment.Peer
	err := c.cfg.Store.Tx(ctx, func(q *db.Queries) error {
		now := c.now().Unix()
		tokenName, err := q.ConsumeNodeJoinToken(ctx, db.ConsumeNodeJoinTokenParams{TokenHash: secretHash, Now: now})
		if errors.Is(err, sql.ErrNoRows) {
			return enrollment.ErrDenied
		} else if err != nil {
			return err
		}
		if _, err := q.GetNodeByFingerprint(ctx, fingerprint); err == nil {
			return enrollment.ErrDenied // one certificate, one node
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if tokenName != "" {
			name = tokenName
		}
		peer = enrollment.Peer{ID: id.New("node"), Name: name}
		return q.CreateNode(ctx, db.CreateNodeParams{ID: peer.ID, Name: peer.Name, CertFingerprint: fingerprint, CreatedAt: now})
	})
	if err == nil {
		c.log.Info("node joined", "node", peer.ID, "name", peer.Name)
	}
	return peer, err
}

// Authenticate implements enrollment.Registry.
func (c *Cluster) Authenticate(ctx context.Context, fingerprint string) (enrollment.Peer, error) {
	n, err := c.cfg.Store.GetNodeByFingerprint(ctx, fingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return enrollment.Peer{}, enrollment.ErrDenied
	} else if err != nil {
		return enrollment.Peer{}, err
	}
	return enrollment.Peer{ID: n.ID, Name: n.Name}, nil
}

// RemoveNode deletes an edge node and disconnects it. It refuses while the
// node hosts agents unless force is set and the node is offline; forcing
// forgets those agents (their disks stay on the lost machine).
func (c *Cluster) RemoveNode(ctx context.Context, nodeID string, force bool) error {
	if nodeID == LocalID {
		return errors.New("the built-in local node cannot be removed")
	}
	c.membership.Lock()
	defer c.membership.Unlock()
	var forgotten int
	err := c.cfg.Store.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.GetNode(ctx, nodeID); err != nil {
			return err
		}
		sbs, err := q.ListNodeSandboxes(ctx, nodeID)
		if err != nil {
			return err
		}
		if len(sbs) > 0 {
			if !force {
				return fmt.Errorf("%w (%d); delete them first", ErrNodeInUse, len(sbs))
			}
			if c.remote(nodeID) != nil {
				return fmt.Errorf("%w (%d) and is online; delete them first", ErrNodeInUse, len(sbs))
			}
		}
		forgotten = len(sbs)
		for _, sb := range sbs {
			if err := store.RemoveAgent(ctx, q, sb.AgentID); err != nil {
				return err
			}
		}
		return q.DeleteNode(ctx, nodeID)
	})
	if err != nil {
		return err
	}
	c.cfg.Store.PurgeDeleted()
	if r := c.remote(nodeID); r != nil {
		_ = r.Close()
	}
	c.log.Info("node removed", "node", nodeID, "forgotten_agents", forgotten)
	return nil
}

// ClearNodeCache clears the shared cache (all or one ecosystem) on nodeID.
func (c *Cluster) ClearNodeCache(ctx context.Context, nodeID, ecosystem string) (nodecache.ClearResult, error) {
	if _, err := c.cfg.Store.GetNode(ctx, nodeID); err != nil {
		return nodecache.ClearResult{}, err
	}
	n, err := c.byNode(ctx, nodeID)
	if err != nil {
		return nodecache.ClearResult{}, err
	}
	ch, ok := n.(CacheHost)
	if !ok {
		return nodecache.ClearResult{}, ErrCacheUnsupported
	}
	res, err := ch.ClearCache(ctx, ecosystem)
	if err != nil {
		return nodecache.ClearResult{}, err
	}
	st := res.Cache
	c.mu.Lock()
	if c.cache == nil {
		c.cache = map[string]*nodecache.Stats{}
	}
	c.cache[nodeID] = &st
	c.mu.Unlock()
	c.log.Info("node shared cache cleared", "node", nodeID, "ecosystem", ecosystem, "freed_bytes", res.FreedBytes, "removed_entries", res.RemovedEntries)
	return res, nil
}

// Name implements Node. The cluster has no single driver; see Place.
func (c *Cluster) Name(ctx context.Context) (string, error) { return "cluster", ctx.Err() }

// Create implements Node on the node the agent was placed on.
func (c *Cluster) Create(ctx context.Context, s sandbox.Spec) (sandbox.ID, error) {
	n, err := c.forAgent(ctx, s.AgentID)
	if err != nil {
		return "", err
	}
	return n.Create(ctx, s)
}

// Start implements Node.
func (c *Cluster) Start(ctx context.Context, sid sandbox.ID, b sandbox.Boot) error {
	n, err := c.forSandbox(ctx, sid)
	if err != nil {
		return err
	}
	return n.Start(ctx, sid, b)
}

// Stop implements Node.
func (c *Cluster) Stop(ctx context.Context, sid sandbox.ID) error {
	n, err := c.forSandbox(ctx, sid)
	if err != nil {
		return err
	}
	return n.Stop(ctx, sid)
}

// Destroy implements Node.
func (c *Cluster) Destroy(ctx context.Context, sid sandbox.ID, o sandbox.DestroyOpts) error {
	n, err := c.forSandbox(ctx, sid)
	if errors.Is(err, sandbox.ErrNotFound) {
		// No sandbox is recorded under this id. The manager asks by agent id to
		// clear what a failed creation or clone left on the agent's node.
		n, err = c.forAgent(ctx, string(sid))
	}
	if err != nil {
		return err
	}
	return n.Destroy(ctx, sid, o)
}

// Status implements Node.
func (c *Cluster) Status(ctx context.Context, sid sandbox.ID) (sandbox.Status, error) {
	n, err := c.forSandbox(ctx, sid)
	if errors.Is(err, sandbox.ErrNotFound) {
		return sandbox.Status{State: sandbox.StateMissing}, nil
	} else if err != nil {
		return sandbox.Status{}, err
	}
	return n.Status(ctx, sid)
}

// Rebuild implements Node.
func (c *Cluster) Rebuild(ctx context.Context, sid sandbox.ID, s sandbox.Spec) error {
	n, err := c.forSandbox(ctx, sid)
	if err != nil {
		return err
	}
	return n.Rebuild(ctx, sid, s)
}

// Clone implements Node on the node that hosts the source: disks never leave
// their node, so a clone is placed with its source.
func (c *Cluster) Clone(ctx context.Context, src sandbox.ID, s sandbox.Spec) (sandbox.ID, error) {
	n, err := c.forSandbox(ctx, src)
	if err != nil {
		return "", err
	}
	return n.Clone(ctx, src, s)
}

// Attach implements Node.
func (c *Cluster) Attach(ctx context.Context, sid sandbox.ID) error {
	n, err := c.forSandbox(ctx, sid)
	if err != nil {
		return err
	}
	return n.Attach(ctx, sid)
}

// WaitConnected implements Node.
func (c *Cluster) WaitConnected(ctx context.Context, agentID string) error {
	n, err := c.forAgent(ctx, agentID)
	if err != nil {
		return err
	}
	return n.WaitConnected(ctx, agentID)
}

// Connected implements Node. Agents of a disconnected node are not connected.
func (c *Cluster) Connected(ctx context.Context, agentID string) (bool, error) {
	n, err := c.forAgent(ctx, agentID)
	if errors.Is(err, sandbox.ErrUnreachable) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return n.Connected(ctx, agentID)
}

// Disconnect implements Node.
func (c *Cluster) Disconnect(ctx context.Context, agentID string) error {
	n, err := c.forAgent(ctx, agentID)
	if errors.Is(err, sandbox.ErrUnreachable) {
		return nil // nothing is connected through a lost node
	} else if err != nil {
		return err
	}
	return n.Disconnect(ctx, agentID)
}

// OpenStream implements Node.
func (c *Cluster) OpenStream(ctx context.Context, agentID string, o tunnel.Open) (io.ReadWriteCloser, error) {
	n, err := c.forAgent(ctx, agentID)
	if err != nil {
		return nil, errors.Join(err, tunnel.ErrNotConnected)
	}
	return n.OpenStream(ctx, agentID, o)
}

// HarnessInstalling implements sandbox.HarnessNoter.
func (c *Cluster) HarnessInstalling(ctx context.Context, sid sandbox.ID) error {
	h, err := c.harnessNoter(ctx, sid)
	if h == nil || err != nil {
		return err
	}
	return h.HarnessInstalling(ctx, sid)
}

// HarnessInstalled implements sandbox.HarnessNoter.
func (c *Cluster) HarnessInstalled(ctx context.Context, sid sandbox.ID, pages sandbox.HarnessPages) error {
	h, err := c.harnessNoter(ctx, sid)
	if h == nil || err != nil {
		return err
	}
	return h.HarnessInstalled(ctx, sid, pages)
}

func (c *Cluster) harnessNoter(ctx context.Context, sid sandbox.ID) (sandbox.HarnessNoter, error) {
	n, err := c.forSandbox(ctx, sid)
	if err != nil {
		return nil, err
	}
	h, _ := n.(sandbox.HarnessNoter)
	return h, nil
}

// SetTunnelToken implements Node.
func (c *Cluster) SetTunnelToken(ctx context.Context, agentID, hash string) error {
	n, err := c.forAgent(ctx, agentID)
	if err != nil {
		return err
	}
	return n.SetTunnelToken(ctx, agentID, hash)
}

// NextIncoming implements Node for all connected nodes.
func (c *Cluster) NextIncoming(ctx context.Context) (Incoming, io.ReadWriteCloser, error) {
	select {
	case e := <-c.incoming:
		return e.info, e.stream, nil
	case <-ctx.Done():
		return Incoming{}, nil, ctx.Err()
	}
}

// NextIntercept implements Node for all connected nodes.
func (c *Cluster) NextIntercept(ctx context.Context) (InterceptRequest, io.ReadWriteCloser, error) {
	select {
	case e := <-c.intercepts:
		return e.info, e.stream, nil
	case <-ctx.Done():
		return InterceptRequest{}, nil, ctx.Err()
	}
}

// SetAgentConfigs implements Node. Each connected node receives only the
// configuration (and so the decrypted secrets) of its own agents.
func (c *Cluster) SetAgentConfigs(ctx context.Context, configs []AgentConfig) error {
	sbs, err := c.cfg.Store.ListSandboxes(ctx)
	if err != nil {
		return err
	}
	nodeOf := make(map[string]string, len(sbs))
	for _, sb := range sbs {
		nodeOf[sb.AgentID] = cmp.Or(sb.NodeID, LocalID)
	}
	byNode := map[string][]AgentConfig{}
	for _, cfg := range configs {
		if nodeID, ok := nodeOf[cfg.ID]; ok {
			byNode[nodeID] = append(byNode[nodeID], cfg)
		}
	}
	var errs []error
	for nodeID, n := range c.connected() {
		if err := n.SetAgentConfigs(ctx, byNode[nodeID]); err != nil && !errors.Is(err, sandbox.ErrUnreachable) {
			errs = append(errs, fmt.Errorf("node %s: %w", nodeID, err))
		}
	}
	return errors.Join(errs...)
}

// CACertificate implements Node: all nodes share the controller's egress CA.
func (c *Cluster) CACertificate(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.cfg.CA != nil {
		return append([]byte(nil), c.cfg.CA.CertPEM()...), nil
	}
	if c.cfg.Local != nil {
		return c.cfg.Local.CACertificate(ctx)
	}
	return nil, errors.New("egress CA unavailable")
}

// AgentCapacity reports the capacity of the node that hosts the agent's
// sandbox, as placement sees it. It fails if that node is offline or cannot say.
func (c *Cluster) AgentCapacity(ctx context.Context, agentID string) (Capacity, error) {
	n, err := c.forAgent(ctx, agentID)
	if err != nil {
		return Capacity{}, err
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return n.Capacity(cctx)
}

// Capacity implements Node as the sum over connected nodes.
func (c *Cluster) Capacity(ctx context.Context) (Capacity, error) {
	var total Capacity
	for _, n := range c.connected() {
		capacity, err := n.Capacity(ctx)
		if err != nil {
			continue
		}
		total.CPUs += capacity.CPUs
		total.MemoryBytes += capacity.MemoryBytes
		total.DiskBytes += capacity.DiskBytes
	}
	return total, ctx.Err()
}

// moveCounter counts what passes through it and reports it.
type moveCounter struct {
	r        io.Reader
	done     int64
	total    int64
	progress func(done, total int64)
}

func (m *moveCounter) Read(p []byte) (int, error) {
	n, err := m.r.Read(p)
	if n > 0 {
		m.done += int64(n)
		if m.progress != nil {
			m.progress(m.done, m.total)
		}
	}
	return n, err
}

// MoveHome copies the home disk of the stopped sandbox src, which lives on
// fromNode, into a new sandbox for spec.AgentID on toNode, whose system disk is
// provisioned fresh there. The data passes through the controller; progress
// is called as it does. The source is left untouched: the caller records the
// new placement and then removes it with DestroyOn.
func (c *Cluster) MoveHome(ctx context.Context, src sandbox.ID, fromNode, toNode string, spec sandbox.Spec, progress func(done, total int64)) (sandbox.ID, error) {
	fromNode, toNode = cmp.Or(fromNode, LocalID), cmp.Or(toNode, LocalID)
	if fromNode == toNode {
		return "", errors.New("the machine is already on that node")
	}
	from, err := c.byNode(ctx, fromNode)
	if err != nil {
		return "", err
	}
	to, err := c.byNode(ctx, toNode)
	if err != nil {
		return "", err
	}
	exp, ok := from.(HomeMover)
	if !ok {
		return "", ErrMoveUnsupported
	}
	imp, ok := to.(HomeMover)
	if !ok {
		return "", ErrMoveUnsupported
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	meta, rc, err := exp.ExportHome(ctx, src)
	if err != nil {
		return "", fmt.Errorf("export from the source node: %w", err)
	}
	defer rc.Close()
	if progress != nil {
		progress(0, meta.DataBytes)
	}
	counter := &moveCounter{r: rc, total: meta.DataBytes, progress: progress}
	id, err := imp.ImportHome(ctx, spec, meta, counter, nil)
	if err != nil {
		return "", err
	}
	return id, nil
}

// DestroyOn destroys the sandbox id on nodeID, whatever the store says hosts
// it: the source of a move, after the agent was placed on its new node.
func (c *Cluster) DestroyOn(ctx context.Context, nodeID string, id sandbox.ID) error {
	n, err := c.byNode(ctx, nodeID)
	if err != nil {
		return err
	}
	return n.Destroy(ctx, id, sandbox.DestroyOpts{})
}
