package main

import (
	"errors"
	"net"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/node/enrollment"
)

// A node asks a controller that is down at least every 0.75 s (with jitter),
// and one that turns it down less and less often.
func TestRedialLimit(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	id, err := enrollment.NewIdentity("node")
	if err != nil {
		t.Fatal(err)
	}
	pemData, err := id.MarshalPEM()
	if err != nil {
		t.Fatal(err)
	}
	_, refused := enrollment.Connect(t.Context(), &enrollment.State{Endpoint: addr, Identity: string(pemData)})
	for name, c := range map[string]struct {
		err  error
		want time.Duration
	}{
		"nobody listens": {refused, 500 * time.Millisecond},
		"rejected":       {errors.New("the controller closed the connection"), 30 * time.Second},
	} {
		if got := redialLimit(c.err); got != c.want {
			t.Errorf("%s (%v): %s, want %s", name, c.err, got, c.want)
		}
	}
}
