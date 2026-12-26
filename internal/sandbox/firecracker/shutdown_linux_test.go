//go:build linux

package firecracker

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/sandboxd"
)

func TestAskShutdown(t *testing.T) {
	down := errors.New("no tunnel")
	for name, tc := range map[string]struct {
		tunnel func(context.Context, sandbox.ID) error
		// refused connections before init listens
		refused int
		want    bool
	}{
		"the tunnel answers":       {tunnel: func(context.Context, sandbox.ID) error { return nil }},
		"no tunnel":                {tunnel: func(context.Context, sandbox.ID) error { return down }, want: true},
		"no tunnel, still booting": {tunnel: func(context.Context, sandbox.ID) error { return down }, refused: 2, want: true},
		"the tunnel hangs":         {tunnel: func(ctx context.Context, _ sandbox.ID) error { <-ctx.Done(); return ctx.Err() }, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := unitDriver(t)
			d.cfg.Shutdown = tc.tunnel
			root := d.jailRoot("ag_a")
			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			ln, err := net.Listen("unix", filepath.Join(root, vsockPath)) //nolint:noctx // test
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			asked := make(chan struct{}, 1)
			go func() {
				for n := 0; ; n++ {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					r := bufio.NewReader(c)
					line, _ := r.ReadString('\n')
					if n >= tc.refused && line == "CONNECT 1101\n" {
						_, _ = io.WriteString(c, "OK 1073741824\n")
						if req, _ := r.ReadString('\n'); req == sandboxd.ShutdownRequest {
							_, _ = io.WriteString(c, sandboxd.ShutdownReply)
							asked <- struct{}{}
						}
					}
					_ = c.Close()
				}
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			end := d.askShutdown(ctx, "ag_a", &manifest{Resumable: true})
			if tc.want {
				select {
				case <-asked:
				case <-ctx.Done():
					t.Fatal("init was not asked")
				}
			}
			end()
			if len(asked) != 0 {
				t.Fatal("init was asked again, or without need")
			}
		})
	}
}

// A guest that cannot be asked (an old sandboxd) must not keep end waiting.
func TestAskShutdownEnds(t *testing.T) {
	d := unitDriver(t)
	end := d.askShutdown(t.Context(), "ag_a", &manifest{Resumable: true})
	done := make(chan struct{})
	go func() { end(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still asking")
	}
}
