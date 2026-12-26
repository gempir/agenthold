package sandbox

import "time"

// SetRetryDelays shortens the waits between tries of a failed reconcile.
func (m *Manager) SetRetryDelays(d ...time.Duration) { m.retryDelays = d }
