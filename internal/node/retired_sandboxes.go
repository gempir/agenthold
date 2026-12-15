package node

import (
	"context"
	"errors"

	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/store/db"
)

// CleanRetiredSandboxes removes machines queued by a database migration. A
// failed deletion stays queued so it can be retried after a restart or reconnect.
func (c *Cluster) CleanRetiredSandboxes(ctx context.Context, nodeID string) error {
	ids, err := c.cfg.Store.ListRetiredSandboxes(ctx, nodeID)
	if err != nil {
		return err
	}
	var failures error
	for _, id := range ids {
		err := c.DestroyOn(ctx, nodeID, sandbox.ID(id))
		if err != nil && !errors.Is(err, sandbox.ErrNotFound) {
			failures = errors.Join(failures, err)
			continue
		}
		failures = errors.Join(failures, c.cfg.Store.DeleteRetiredSandbox(ctx, db.DeleteRetiredSandboxParams{
			NodeID: nodeID, SandboxID: id,
		}))
	}
	return failures
}
