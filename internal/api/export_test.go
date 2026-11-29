package api

import "time"

// SetOverviewTiming changes the overview's stats timeout and cache lifetime
// until the returned function is called. Tests using it must not run in parallel.
func SetOverviewTiming(timeout, ttl time.Duration) (restore func()) {
	t, l := overviewStatsTimeout, overviewStatsTTL
	overviewStatsTimeout, overviewStatsTTL = timeout, ttl
	return func() { overviewStatsTimeout, overviewStatsTTL = t, l }
}

// SetRoleRecheck changes how often long-lived connections re-check a user's
// role, for tests. Call from TestMain before parallel tests start.
func SetRoleRecheck(d time.Duration) (restore func()) {
	old := roleRecheck
	roleRecheck = d
	return func() { roleRecheck = old }
}
