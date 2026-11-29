package api_test

import (
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var goroutineHead = regexp.MustCompile(`^goroutine (\d+) \[`)

// goroutines returns the stacks of all goroutines by id.
func goroutines() map[string]string {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	out := map[string]string{}
	for _, g := range strings.Split(string(buf), "\n\n") {
		if m := goroutineHead.FindStringSubmatch(g); m != nil {
			out[m[1]] = g
		}
	}
	return out
}

// checkNoGoroutinesLeft waits briefly after the suite finishes and reports
// whether any goroutine from the code under test is still running. Running
// this once in TestMain catches leaks across the entire package while letting
// individual tests run in parallel.
func checkNoGoroutinesLeft(before map[string]string) bool {
	var left []string
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		left = left[:0]
		for id, g := range goroutines() {
			if _, old := before[id]; old || !strings.Contains(g, "gempir/agenthold/") || strings.Contains(g, "checkNoGoroutinesLeft") || strings.Contains(g, "TestMain") {
				continue
			}
			left = append(left, g)
		}
		if len(left) == 0 || time.Now().After(deadline) {
			break
		}
	}
	for _, g := range left {
		fmt.Fprintf(os.Stderr, "goroutine still running after test suite teardown:\n%s\n", g)
	}
	return len(left) == 0
}
