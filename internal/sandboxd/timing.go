package sandboxd

import "time"

// SetServiceTiming shortens supervision timing for tests and returns a restore function.
func SetServiceTiming(minBackoff, maxBackoff, healthy, grace time.Duration) func() {
	a, b, c, d := serviceMinBackoff, serviceMaxBackoff, serviceHealthy, serviceStopGrace
	serviceMinBackoff, serviceMaxBackoff, serviceHealthy, serviceStopGrace = minBackoff, maxBackoff, healthy, grace
	return func() { serviceMinBackoff, serviceMaxBackoff, serviceHealthy, serviceStopGrace = a, b, c, d }
}

// SetBrowserTiming changes how long input settles and when an unused browser
// stops, and returns a restore function.
func SetBrowserTiming(settle, idle time.Duration) func() {
	a, b := browserSettle, browserIdle
	browserSettle, browserIdle = settle, idle
	return func() { browserSettle, browserIdle = a, b }
}

// SetHarnessDrain changes how long the harness bridge waits for remaining output
// or process exit after stdout closes, for tests.
func SetHarnessDrain(d time.Duration) func() {
	old := harnessDrainNs.Swap(int64(d))
	return func() { harnessDrainNs.Store(old) }
}
