// Package sandbox defines the driver interface that isolates agents and the
// manager that drives each agent's sandbox through its lifecycle.
package sandbox

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"strings"
)

// ID identifies a sandbox inside its driver. It is stable for the life of the
// sandbox, including rebuilds.
type ID string

// MaxDiskGB bounds the size of the writable disks in GiB.
const MaxDiskGB = 1 << 20

// Resources limits a sandbox. Zero means "driver default / unlimited".
type Resources struct {
	CPUs     float64 // fractional cores
	MemoryMB int64
	DiskGB   int64 // best effort; not every driver can enforce it
}

// Spec describes a sandbox.
type Spec struct {
	// AgentID is the platform's agent id. Drivers use it to name and label resources.
	AgentID string
	// Image is the internal base revision used when comparing applied specs.
	Image string
	// Layers are logical read-only rootfs layer references stacked above the
	// base image, highest precedence first.
	Layers    []string `json:"layers,omitempty"`
	Resources Resources
	// Env is added to processes started by sandboxd.
	Env map[string]string
}

// State is what a driver reports about a sandbox.
type State string

// Driver-level states.
const (
	StateMissing State = "missing" // the driver does not know this sandbox
	StateCreated State = "created" // exists, not running
	StateRunning State = "running"
	StateStopped State = "stopped" // exited or stopped; disk kept
)

// Status is the driver's view of a sandbox.
type Status struct {
	State State
	// Detail is a human-readable hint, for example an exit code.
	Detail string
	// GatewayIP is the address the sandbox reaches the server at, if known.
	GatewayIP string
	// Subnet is the sandbox's network, used to attribute its traffic.
	Subnet netip.Prefix
}

// Boot is the per-boot configuration for sandboxd. The driver knows how the
// sandbox reaches the server and turns TunnelPort into a URL.
type Boot struct {
	AgentID    string
	Token      string
	TunnelPort int
	// Hostname of the guest (a valid DNS label); empty means "agent".
	Hostname string
	// Files are written into the sandbox before it starts (path -> content),
	// for example the egress CA certificate.
	Files map[string][]byte
	// Env adds node-local per-boot environment variables (such as shared cache
	// endpoints) without changing Spec.Env or triggering NeedsRebuild.
	Env map[string]string `json:"env,omitempty"`
}

// ServerPlaceholder in Spec.Env values is replaced by the address sandboxes
// use to reach the server.
const ServerPlaceholder = "{{server}}"

// SandboxdDir is where the guest base image contains the sandboxd binary.
const SandboxdDir = "/opt/agenthold"

// DestroyOpts controls what Destroy removes.
type DestroyOpts struct {
	KeepHome bool
}

// Driver isolates sandboxes. Implementations must be safe for concurrent use
// and idempotent where noted.
type Driver interface {
	// Name is the driver's name, e.g. "firecracker".
	Name() string
	// Create provisions persistent disks and a private network without starting the guest.
	Create(ctx context.Context, spec Spec) (ID, error)
	// Start starts a created or stopped sandbox with a fresh boot configuration
	// (delivered through a read-only config disk before sandboxd runs). Starting a
	// running sandbox is a no-op.
	Start(ctx context.Context, id ID, boot Boot) error
	// Stop stops a sandbox and keeps its disk ("sleep"). Stopping a stopped sandbox is a no-op.
	Stop(ctx context.Context, id ID) error
	// Destroy removes the sandbox. Destroying a missing sandbox is a no-op.
	Destroy(ctx context.Context, id ID, opts DestroyOpts) error
	// Status reports the sandbox's state. Unknown ids report StateMissing, not an error.
	Status(ctx context.Context, id ID) (Status, error)
	// Rebuild resets the system disk using spec and the current base image,
	// keeping the id and home disk. The sandbox ends up stopped.
	Rebuild(ctx context.Context, id ID, spec Spec) error
	// Clone provisions a new, stopped sandbox for spec.AgentID whose system
	// and home disks are copies of src's. src must not be running (the manager
	// guarantees it; drivers refuse with ErrRunning). The clone has its own
	// network allocation and boots as its own machine. A clone that fails or is
	// cancelled leaves nothing behind. Cloning onto an existing sandbox of
	// spec.AgentID returns it unchanged.
	Clone(ctx context.Context, src ID, spec Spec) (ID, error)
}

// Attacher is implemented by drivers that must reconnect the server to a
// running sandbox after the server itself was restarted or recreated.
type Attacher interface {
	Attach(ctx context.Context, id ID) error
}

// DiskAccounter is implemented by drivers that know the disk their sandboxes'
// files occupy.
type DiskAccounter interface {
	// AllocatedDiskBytes is the space (st_blocks, not the apparent size of the
	// sparse files) all sandboxes' disks occupy on the node.
	AllocatedDiskBytes(ctx context.Context) (uint64, error)
	// SandboxDiskBytes is the space each sandbox's disks occupy, by id.
	SandboxDiskBytes(ctx context.Context) (map[ID]uint64, error)
}

// DiskSizer is implemented by drivers whose machines' disks have a size: the
// space a new machine can grow to take on the node.
type DiskSizer interface {
	NewSandboxDiskBytes() uint64
}

// HomeExport describes the home disk a HomeMover exports.
type HomeExport struct {
	// Size is the disk's apparent size in bytes.
	Size int64 `json:"size"`
	// DataBytes is about how much data the export carries (the disk's
	// allocated space); progress is measured against it.
	DataBytes int64 `json:"dataBytes"`
}

// HomeMover is implemented by drivers that can move a sandbox to another
// node: its home disk travels, the system disk is provisioned anew from the
// receiving node's base image and the spec's layers (like Rebuild).
type HomeMover interface {
	// ExportHome streams the home disk of the stopped sandbox id (a
	// diskcopy stream). While the stream is open the sandbox cannot be
	// started, rebuilt or destroyed. Closing the reader ends the export.
	ExportHome(ctx context.Context, id ID) (HomeExport, io.ReadCloser, error)
	// ImportHome provisions a new, stopped sandbox for spec.AgentID whose home
	// disk is read from r (an ExportHome stream). progress, if set, is called
	// with the data bytes received so far. A failed or cancelled import
	// leaves nothing behind. A sandbox of spec.AgentID that already exists
	// on this node is a leftover of an earlier move and is replaced.
	ImportHome(ctx context.Context, spec Spec, meta HomeExport, r io.Reader, progress func(int64)) (ID, error)
}

// HarnessPages says where the program of a newly installed harness version is on
// a sandbox's disks: runs of 4 KiB pages, each the first and the one after the
// last. The guest reports it, so it is only good for a guess what to read.
type HarnessPages struct {
	// New is the program on the home disk, Old what other versions' programs
	// take there, and OldLayer what the image's version takes in its layer.
	New      [][2]int64 `json:"new"`
	Old      [][2]int64 `json:"old,omitempty"`
	OldLayer [][2]int64 `json:"oldLayer,omitempty"`
}

// HarnessNoter is implemented by drivers that read a sandbox's harness ahead of
// its start, and want to know when a new version was installed.
type HarnessNoter interface {
	// HarnessInstalling tells that the sandbox starts to install a version.
	HarnessInstalling(ctx context.Context, id ID) error
	// HarnessInstalled tells where that version's program is, or that it was
	// installed but nobody knows where (no pages).
	HarnessInstalled(ctx context.Context, id ID, pages HarnessPages) error
}

// ErrNotFound is returned by Start and Stop for unknown sandboxes.
var ErrNotFound = errors.New("sandbox not found")

// ErrRunning is returned by Clone when the source sandbox is running.
var ErrRunning = errors.New("sandbox is running")

// ErrUnreachable is returned when the node that hosts a sandbox is not
// connected. The sandbox's persisted state is kept until the node returns.
var ErrUnreachable = errors.New("node is unreachable")

// ErrNoCapacity is returned when no connected node can take a new agent.
var ErrNoCapacity = errors.New("no node is available to run agents")

// Placement is where a new agent's sandbox lives for its whole life.
type Placement struct {
	NodeID string
	Driver string
}

// Placer is implemented by backends that span several nodes.
type Placer interface {
	Place(ctx context.Context) (Placement, error)
}

// LocalNodeID is the node id of the controller's built-in node.
const LocalNodeID = "local"

// ErrUnknownNode is returned when a requested node is not registered.
var ErrUnknownNode = errors.New("unknown node")

// NodeUnavailableError is returned when a requested node exists but cannot
// take the agent now: it is offline, cannot report its capacity or has too
// little memory. Msg says which and is meant for the user.
type NodeUnavailableError struct{ Msg string }

func (e *NodeUnavailableError) Error() string { return e.Msg }

// PlaceRequest asks for a placement. An empty NodeID is automatic placement;
// otherwise the agent goes to exactly that node or the request fails.
type PlaceRequest struct {
	NodeID string
	// MemoryMB is the memory the agent is configured with. A requested node
	// must have at least this much available.
	MemoryMB int64
	// DiskGB is the configured writable disk size in GiB. Zero uses the node default.
	DiskGB int64
	// AllowedArches restricts placement to nodes whose CPU architecture
	// matches one of the listed values (empty allows any architecture).
	AllowedArches []string
}

// NodePlacer is implemented by backends that can place an agent on a node
// the caller chose.
type NodePlacer interface {
	PlaceOn(ctx context.Context, req PlaceRequest) (Placement, error)
}

// Reachability is implemented by backends whose nodes can be disconnected.
// Reachable returns an error wrapping ErrUnreachable when the agent's node is
// not connected.
type Reachability interface {
	Reachable(ctx context.Context, agentID string) error
}

// Hostname turns an agent name into a hostname: lowercase letters, digits and
// single hyphens, at most 63 characters. It returns "" when nothing usable is
// left, which makes the guest fall back to "agent".
func Hostname(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
	}
	h := b.String()
	if len(h) > 63 {
		h = strings.TrimRight(h[:63], "-")
	}
	return h
}
