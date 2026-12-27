package tunnel

import (
	"bytes"
	"testing"
)

func TestLimitWriterAcrossFrames(t *testing.T) {
	var buf bytes.Buffer
	w := LimitWriter(&buf, 4)
	for _, part := range []string{"abc", "d"} {
		if _, err := w.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.Write([]byte("e")); err == nil || buf.String() != "abcd" {
		t.Fatalf("limit ignored: %q, %v", buf.String(), err)
	}
}
