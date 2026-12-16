package api

import (
	"strings"
	"testing"
)

func TestCLILoginExitMessage(t *testing.T) {
	msg := cliLoginExitMessage(127, "gh auth login --web", "sweater")
	if !strings.HasPrefix(msg, "gh is not installed") || !strings.Contains(msg, `"sweater"`) || !strings.Contains(msg, "Restart") {
		t.Fatalf("command not found: %q", msg)
	}
	if msg := cliLoginExitMessage(1, "gh auth login", "sweater"); msg != "CLI login exited with code 1" {
		t.Fatalf("exit 1: %q", msg)
	}
}
