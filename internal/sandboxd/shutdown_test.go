package sandboxd

import (
	"io"
	"net"
	"testing"
	"time"
)

func TestAnswerShutdown(t *testing.T) {
	for in, want := range map[string]int{ShutdownRequest: 1, "sHutdown\n": 0, "shut": 0} {
		host, guest := net.Pipe()
		_ = host.SetDeadline(time.Now().Add(5 * time.Second))
		reply := make(chan string, 1)
		go func() {
			_, _ = io.WriteString(host, in)
			if want == 0 {
				_ = host.Close()
			}
			b, _ := io.ReadAll(host)
			reply <- string(b)
		}()
		calls := 0
		err := answerShutdown(guest, func() { calls++ })
		_ = guest.Close()
		if got := <-reply; calls != want || (err == nil) != (want == 1) || (want == 1 && got != ShutdownReply) {
			t.Errorf("%q: %d shutdowns, reply %q, err %v", in, calls, got, err)
		}
	}
}
