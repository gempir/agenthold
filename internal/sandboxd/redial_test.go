package sandboxd

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/tunnel"
)

// A machine asks a server that is down at least twice a second, and one that
// turns it down less and less often.
func TestRedialLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	url := srv.URL
	rejected := tunnel.Dial(t.Context(), url, "ag_1", "old", nil)
	srv.Close()
	refused := tunnel.Dial(t.Context(), url, "ag_1", "old", nil)
	for name, c := range map[string]struct {
		err  error
		want time.Duration
	}{
		"refused":         {refused, 500 * time.Millisecond},
		"packets dropped": {&net.OpError{Op: "dial", Err: context.DeadlineExceeded}, 500 * time.Millisecond},
		"rejected":        {rejected, 10 * time.Second},
		"tunnel ended":    {errors.New("tunnel closed"), 10 * time.Second},
	} {
		if got := redialLimit(c.err); got != c.want {
			t.Errorf("%s (%v): %s, want %s", name, c.err, got, c.want)
		}
	}
}
