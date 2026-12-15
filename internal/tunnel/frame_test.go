package tunnel

import (
	"bytes"
	"testing"
)

type countingWriter struct {
	buf    bytes.Buffer
	writes int
}

func (c *countingWriter) Write(p []byte) (int, error) {
	c.writes++
	return c.buf.Write(p)
}

func TestWriteFrameSingleWriteAndRoundTrip(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		typ  FrameType
		size int
	}{
		{"empty", FrameEOF, 0},
		{"keystroke", FrameData, 1},
		{"stack_boundary", FrameData, stackFrameBuf},
		{"pool_mid", FrameData, 16 * 1024},
		{"pool_boundary", FrameData, poolFrameBuf},
		{"large", FrameData, poolFrameBuf + 4096},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			payload := make([]byte, tc.size)
			for i := range payload {
				payload[i] = byte(i*31 + 7)
			}
			var cw countingWriter
			if err := WriteFrame(&cw, tc.typ, payload); err != nil {
				t.Fatalf("WriteFrame: %v", err)
			}
			if cw.writes != 1 {
				t.Fatalf("writes = %d, want 1", cw.writes)
			}
			gotTyp, gotPayload, err := ReadFrame(&cw.buf, nil)
			if err != nil {
				t.Fatalf("ReadFrame: %v", err)
			}
			if gotTyp != tc.typ {
				t.Fatalf("type = %d, want %d", gotTyp, tc.typ)
			}
			if !bytes.Equal(gotPayload, payload) {
				t.Fatalf("payload mismatch (len %d vs %d)", len(gotPayload), len(payload))
			}
		})
	}
}
