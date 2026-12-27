package tunnel

import (
	"errors"
	"fmt"
	"testing"
)

func TestMissingFile(t *testing.T) {
	if !IsMissingFile(fmt.Errorf("read: %w", &RemoteError{Msg: "open /home/file: no such file or directory"})) {
		t.Fatal("missing guest file rejected")
	}
	for _, err := range []error{nil, errors.New("dial: no such file or directory"), &RemoteError{Msg: "remove /home/file: permission denied"}} {
		if IsMissingFile(err) {
			t.Fatalf("ignored %v", err)
		}
	}
}
