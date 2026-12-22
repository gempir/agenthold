package sandbox

import "testing"

func TestHostname(t *testing.T) {
	for in, want := range map[string]string{
		"tay": "tay", "My Agent!": "my-agent", "  --x__y--": "x-y", "日本": "", "": "",
	} {
		if got := Hostname(in); got != want {
			t.Errorf("Hostname(%q) = %q, want %q", in, got, want)
		}
	}
}
