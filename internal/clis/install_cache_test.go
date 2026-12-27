package clis

import "testing"

func TestInstallHashes(t *testing.T) {
	for _, raw := range []string{"", "null", `{"old":"partial","bad":false}`} {
		hashes := installHashes([]byte(raw))
		if len(hashes) != 0 {
			t.Fatalf("trusted incomplete cache %q", raw)
		}
		hashes["new"] = "ok"
	}
	if installHashes([]byte(`{"old":"saved"}`))["old"] != "saved" {
		t.Fatal("lost cached install")
	}
}
