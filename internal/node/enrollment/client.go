package enrollment

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/gempir/agenthold/internal/version"
)

// State is what a node persists after joining (mode 0600). Losing it means
// joining again with a new token.
type State struct {
	Endpoint              string `json:"endpoint"`
	ControllerFingerprint string `json:"controllerFingerprint"`
	NodeID                string `json:"nodeId,omitempty"`
	Name                  string `json:"name,omitempty"`
	Identity              string `json:"identity"` // PEM certificate and key
	// ControllerVersion and DownloadURL are what the controller last said about itself: the agenthold
	// version it runs and the /dl/ root it serves downloads from. They survive restarts so a node can
	// fetch its base image without reaching the controller first.
	ControllerVersion string `json:"controllerVersion,omitempty"`
	DownloadURL       string `json:"downloadUrl,omitempty"`
}

// LoadState reads a node's state file.
func LoadState(path string) (*State, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := ParseIdentity([]byte(s.Identity)); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &s, nil
}

// Save writes the state to path (mode 0600).
func (s *State) Save(path string) error { return s.save(path) }

// learn records what the controller said about itself in its welcome.
func (s *State) learn(w welcome) {
	if w.NodeID != "" {
		s.NodeID, s.Name = w.NodeID, w.Name
	}
	if w.ControllerVersion != "" || w.DownloadURL != "" {
		s.ControllerVersion, s.DownloadURL = w.ControllerVersion, w.DownloadURL
	}
}

func (s *State) save(path string) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(path, data)
}

// Join redeems token with a freshly generated node identity, saves the state
// to statePath and returns the authenticated connection, ready for the node
// protocol. The identity is saved before the token is redeemed so that a
// crash right after joining does not lose the key the controller pinned.
func Join(ctx context.Context, statePath string, token Token, name string) (net.Conn, *State, error) {
	id, err := NewIdentity("agenthold-node")
	if err != nil {
		return nil, nil, err
	}
	pemData, err := id.MarshalPEM()
	if err != nil {
		return nil, nil, err
	}
	s := &State{Endpoint: token.Endpoint, ControllerFingerprint: token.Fingerprint, Identity: string(pemData)}
	if err := s.save(statePath); err != nil {
		return nil, nil, fmt.Errorf("save node state: %w", err)
	}
	conn, w, err := handshake(ctx, s, id, hello{Version: protocolVersion, Kind: "join", Secret: token.Secret, Name: name, NodeVersion: version.Version})
	if err != nil {
		// After sending hello the controller may have pinned this identity
		// even if its welcome never arrived. Reconnect with the saved key.
		if !errors.Is(err, errWelcomeLost) {
			_ = os.Remove(statePath)
		}
		return nil, nil, err
	}
	s.learn(w)
	if err := s.save(statePath); err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("save node state: %w", err)
	}
	return conn, s, nil
}

// Connect authenticates a joined node to its controller. It refreshes s.ControllerVersion and
// s.DownloadURL from the controller's reply; saving s is up to the caller.
func Connect(ctx context.Context, s *State) (net.Conn, error) {
	id, err := ParseIdentity([]byte(s.Identity))
	if err != nil {
		return nil, err
	}
	conn, w, err := handshake(ctx, s, id, hello{Version: protocolVersion, Kind: "connect", NodeVersion: version.Version})
	if err == nil {
		s.learn(w)
	}
	return conn, err
}

// errPinMismatch is never retried away: the controller is not the one joined.
var errPinMismatch = errors.New("controller certificate does not match the pinned fingerprint")

// IsDenied reports errors after which retrying the same credentials is useless.
func IsDenied(err error) bool { return errors.Is(err, ErrDenied) || errors.Is(err, errPinMismatch) }

var errWelcomeLost = errors.New("controller welcome lost")

// errNoReply means the controller closed the connection without answering the hello. A controller
// that predates NodeVersion does so: it rejects hellos with fields it does not know.
var errNoReply = errors.New("the controller closed the connection during the handshake; " +
	"it is probably an older release than this node, upgrade the controller first")

// connectTimeout bounds setting up the TCP connection only. TCP repeats an
// unanswered request less and less often, so a new attempt notices a returning
// controller sooner. It leaves time for two lost packets on a slow link.
const connectTimeout = 5 * time.Second

// unansweredError is an attempt that no controller answered.
type unansweredError struct{ error }

func (e unansweredError) Unwrap() error { return e.error }

// IsUnanswered reports whether Connect failed because no controller answered:
// nobody took the connection, or it was closed before TLS was set up, which is
// what a port forwarder in front of a stopped controller does. A controller
// that turns a node down answers first.
func IsUnanswered(err error) bool {
	var u unansweredError
	return errors.As(err, &u)
}

func closedEarly(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET)
}

func handshake(ctx context.Context, s *State, id *Identity, h hello) (net.Conn, welcome, error) {
	var w welcome
	host, _, err := net.SplitHostPort(s.Endpoint)
	if err != nil {
		return nil, w, err
	}
	cfg := &tls.Config{
		ServerName:   host, // for proxies that route by it
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{id.Certificate},
		// The controller certificate is self-signed; it is verified against
		// the fingerprint from the join token instead of a CA.
		InsecureSkipVerify: true, //nolint:gosec // pinned below
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) != 1 || subtle.ConstantTimeCompare([]byte(Fingerprint(raw[0])), []byte(s.ControllerFingerprint)) != 1 {
				return errPinMismatch
			}
			return nil
		},
	}
	dialer := &net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}
	raw, err := dialer.DialContext(ctx, "tcp", s.Endpoint)
	if err != nil {
		return nil, w, unansweredError{err}
	}
	conn := tls.Client(raw, cfg)
	hctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	if err := conn.HandshakeContext(hctx); err != nil {
		_ = raw.Close()
		if errors.Is(err, errPinMismatch) {
			return nil, w, errPinMismatch
		}
		if closedEarly(err) {
			return nil, w, unansweredError{err}
		}
		return nil, w, err
	}
	_ = conn.SetDeadline(time.Now().Add(handshakeTimeout))
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := writeFrame(conn, h); err != nil {
		_ = conn.Close()
		return nil, w, fmt.Errorf("%w: %w", errWelcomeLost, err)
	}
	if err := readFrame(conn, &w); err != nil {
		_ = conn.Close()
		if closedEarly(err) {
			return nil, w, fmt.Errorf("%w: %w: %w", errWelcomeLost, errNoReply, err)
		}
		return nil, w, fmt.Errorf("%w: %w", errWelcomeLost, err)
	}
	if !w.OK || w.Version != protocolVersion {
		_ = conn.Close()
		return nil, w, ErrDenied
	}
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return nil, w, fmt.Errorf("%w: %w", errWelcomeLost, err)
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, w, nil
}
