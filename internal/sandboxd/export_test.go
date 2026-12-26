package sandboxd

import "context"

// SetServiceLogMax changes the rotation size for tests and returns a restore function.
func SetServiceLogMax(n int64) func() {
	old := serviceLogMax
	serviceLogMax = n
	return func() { serviceLogMax = old }
}

// SetHarnessTestHooks orders the harness bridge's steps in tests.
func SetHarnessTestHooks(beforeWait func(pid int), afterStop func()) {
	testHooks.beforeWait, testHooks.afterStop = beforeWait, afterStop
}

// ProcessExited exposes processExited.
var ProcessExited = processExited

// RefreshIndex exposes refreshIndex.
func (d *Daemon) RefreshIndex(ctx context.Context, top string) error { return d.refreshIndex(ctx, top) }
