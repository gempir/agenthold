package api

import (
	"testing"
)

func TestHostOnlyCookie(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in, out string
		keep    bool
	}{
		{"a=1; Path=/; Domain=apps.test; HttpOnly", "a=1; Path=/; HttpOnly", true},
		{"a=1; Domain=.apps.test", "a=1", true},
		{"a=1; Path=/", "a=1; Path=/", true},
		{"a=1; Domain=a; Domain=", "", false}, // repeated: browsers may keep the first
		{"a=1; Domain=ａｐｐｓ.test", "", false},  // fullwidth: browsers may map it to apps.test
		{"a=1; Domain=apps.test; Domain=other", "", false},
		{"ah_preview=x; Path=/", "", false}, // shadows the gate
		{"__Host-ah_preview=x; Path=/; Secure", "", false},
		{"AH_PREVIEW_STATE=x", "", false},
		{"agenthold_session=x", "", false},
		{"=x", "", false},
		{"a=1; Secure; SameSite=None; Partitioned", "a=1; Secure; SameSite=None; Partitioned", true},
	} {
		out, keep := hostOnlyCookie(tc.in)
		if keep != tc.keep || out != tc.out {
			t.Errorf("hostOnlyCookie(%q) = %q, %v; want %q, %v", tc.in, out, keep, tc.out, tc.keep)
		}
	}
}
