package main

import (
	"strings"
	"testing"
)

func TestCaptureStdoutDrainsExcess(t *testing.T) {
	input := strings.Repeat("x", 1<<20)
	r := strings.NewReader(input + "excess")
	if got := captureStdout(r); string(got) != input || r.Len() != 0 {
		t.Fatalf("captured %d bytes, %d unread", len(got), r.Len())
	}
}
