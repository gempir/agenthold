package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// ControlSocketName is the root-only Unix domain socket inside data_dir used by
// `agenthold upgrade` to check whether the running controller is idle before restarting.
const ControlSocketName = "control.sock"

// RuntimeStatus reports whether the running agenthold server has active work in flight.
type RuntimeStatus struct {
	Version      string `json:"version"`
	ActiveTurns  int    `json:"active_turns"`
	ActiveBuilds int    `json:"active_builds"`
	Busy         bool   `json:"busy"`
}

// ControlSocketPath returns the path of the local control socket inside dataDir.
func ControlSocketPath(dataDir string) string {
	return filepath.Join(dataDir, ControlSocketName)
}

// ServeStatus exposes RuntimeStatus over a root-only Unix domain socket at
// <dataDir>/control.sock until ctx is cancelled.
func ServeStatus(ctx context.Context, dataDir string, statusFn func() RuntimeStatus) error {
	if dataDir == "" || statusFn == nil {
		return nil
	}
	sock := ControlSocketPath(dataDir)
	if err := os.Remove(sock); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale control socket: %w", err)
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "unix", sock)
	if err != nil {
		return fmt.Errorf("listen control socket %s: %w", sock, err)
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sock)
		return fmt.Errorf("chmod control socket: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		st := statusFn()
		st.Busy = st.Busy || st.ActiveTurns > 0 || st.ActiveBuilds > 0
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
		_ = os.Remove(sock)
	}()
	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

// ReadStatus queries the running server's local control socket for RuntimeStatus.
func ReadStatus(ctx context.Context, dataDir string) (RuntimeStatus, error) {
	sock := ControlSocketPath(dataDir)
	if _, err := os.Stat(sock); err != nil {
		return RuntimeStatus{}, err
	}
	tr := &http.Transport{
		DialContext: func(dctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(dctx, "unix", sock)
		},
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix/status", nil)
	if err != nil {
		return RuntimeStatus{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return RuntimeStatus{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return RuntimeStatus{}, fmt.Errorf("control socket HTTP %d", resp.StatusCode)
	}
	var st RuntimeStatus
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return RuntimeStatus{}, err
	}
	return st, nil
}
