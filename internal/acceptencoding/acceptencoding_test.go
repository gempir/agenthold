package acceptencoding

import "testing"

func TestPick(t *testing.T) {
	for _, tt := range []struct{ accept, want string }{
		{"", ""},
		{"gzip, deflate, br, zstd", "br"},
		{"gzip", "gzip"},
		{"GZIP;Q=0.5", "gzip"},
		{"br;q=0, gzip", "gzip"},
		{"br;q=0.1, gzip;q=0.9", "gzip"},
		{"br;q=0, gzip;q=0", ""},
		{"identity", ""},
		{"identity;q=1, br;q=0.5", ""},
		{"identity;q=0, gzip", "gzip"},
		{"*", "br"},
		{"*;q=0", ""},
		{"br;q=0, *", "gzip"},
		{"br;q=nonsense", ""},
		{"br;q=NaN", ""},
		{"zstd, deflate", ""},
	} {
		if got := Pick([]string{tt.accept}, "br", "gzip"); got != tt.want {
			t.Errorf("Pick(%q) = %q, want %q", tt.accept, got, tt.want)
		}
	}
	if got := Pick([]string{"gzip;q=0", "br"}, "br", "gzip"); got != "br" {
		t.Errorf("two headers: %q", got)
	}
}
