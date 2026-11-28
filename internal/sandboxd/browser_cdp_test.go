package sandboxd

import "testing"

func TestKeyEvents(t *testing.T) {
	for spec, want := range map[string][2]any{
		"a":         {"keyDown", "a"},
		"Tab":       {"rawKeyDown", nil},
		"Control+a": {"rawKeyDown", nil},
		"Shift+A":   {"keyDown", "A"},
		"Space":     {"keyDown", " "},
		"F5":        {"rawKeyDown", nil},
	} {
		evs, err := keyEvents(spec)
		if err != nil {
			t.Fatalf("%s: %v", spec, err)
		}
		if evs[0]["type"] != want[0] || evs[0]["text"] != want[1] || evs[1]["type"] != "keyUp" {
			t.Fatalf("%s: %v", spec, evs)
		}
	}
	if evs, _ := keyEvents("Control+a"); evs[0]["modifiers"] != 2 || evs[0]["code"] != "KeyA" {
		t.Fatalf("modifiers %v", evs[0])
	}
	for _, bad := range []string{"Foo", "F13", "Hyper+a"} {
		if _, err := keyEvents(bad); err == nil {
			t.Fatalf("%s accepted", bad)
		}
	}
}

func TestNormalizeBrowserURL(t *testing.T) {
	for in, want := range map[string]string{
		"localhost:3000":           "http://localhost:3000",
		"https://example.com/a":    "https://example.com/a",
		"about:blank":              "about:blank",
		"http://[::1]:8080/x?y=1":  "http://[::1]:8080/x?y=1",
		"127.0.0.1:5173/dashboard": "http://127.0.0.1:5173/dashboard",
	} {
		if got, err := normalizeBrowserURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "file:///etc/passwd", "ftp://x", "data:text/html,hi", "http://"} {
		if _, err := normalizeBrowserURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
