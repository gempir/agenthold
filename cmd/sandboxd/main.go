// Command sandboxd is the lean in-guest daemon (and PID 1 init) that runs
// inside every Firecracker agent microVM. Keeping it separate from the full
// agenthold server binary avoids shipping the embedded web UI, SQLite engine,
// auth stack, and Firecracker driver into every guest's initramfs (~6 MiB vs
// ~37 MiB), slashing per-VM pinned ramfs memory and cold-boot time.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"

	"github.com/gempir/agenthold/internal/sandboxd"
	"github.com/gempir/agenthold/internal/version"
)

func main() {
	name := ""
	if len(os.Args) > 0 {
		name = filepath.Base(os.Args[0])
	}
	if os.Getpid() == 1 && (name == "init" || name == "sandboxd") {
		debug.SetGCPercent(25)
		debug.SetMemoryLimit(16 << 20)
		self, err := os.Executable()
		if err != nil {
			self = os.Args[0]
		}
		sandboxd.RunInit(self)
		return
	}
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "sandboxd" {
		args = args[1:]
	}
	if err := runSandboxd(args); err != nil {
		slog.Error("sandboxd", "err", err)
		os.Exit(1)
	}
}

func runSandboxd(args []string) error {
	debug.SetGCPercent(25)
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if len(args) > 0 {
		switch args[0] {
		case "mcp":
			debug.SetMemoryLimit(16 << 20)
			return sandboxd.ServeMCP(os.Stdin, os.Stdout)
		case "gocacheprog":
			return sandboxd.RunGoCacheProg(os.Stdin, os.Stdout)
		case "tools":
			return sandboxd.RunToolsCLI(args[1:], os.Stdin, os.Stdout, os.Stderr)
		case "skills":
			return sandboxd.RunSkillsCLI(args[1:], os.Stdin, os.Stdout, os.Stderr)
		case "net-setup":
			fs := flag.NewFlagSet("net-setup", flag.ExitOnError)
			gw := fs.String("gateway", "", "address of the server on the agent network")
			_ = fs.Parse(args[1:])
			return sandboxd.NetSetup(*gw)
		}
	}
	debug.SetMemoryLimit(32 << 20)
	fs := flag.NewFlagSet("sandboxd", flag.ExitOnError)
	showVersion := fs.Bool("version", false, "print version and exit")
	bootPath := fs.String("boot", envOr("AGENTHOLD_BOOT", sandboxd.BootFile), "boot configuration written by the server")
	_ = fs.Parse(args)
	if *showVersion {
		fmt.Printf("sandboxd %s (%s)\n", version.Version, version.Commit)
		return nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	boot, err := sandboxd.LoadBoot(*bootPath)
	if err != nil {
		return fmt.Errorf("no boot configuration; was this sandbox started by agenthold? %w", err)
	}
	cfg := sandboxd.Config{Boot: boot, Version: version.Version, Logger: logger}
	if sandboxd.InInitChild() {
		_ = os.Unsetenv(sandboxd.EnvInitChild)
		cfg.ServicesFile = sandboxd.ServicesFile
		cfg.BootPath = *bootPath
		cfg.ResumePort = sandboxd.ResumePort
		cfg.MCPListen = sandboxd.MCPHTTPAddr
		cfg.OnShutdown = func() {
			if err := sandboxd.RequestShutdown(); err != nil {
				logger.Error("shutdown", "err", err)
			}
		}
	} else {
		cfg.OnShutdown = stop
	}
	d, err := sandboxd.New(cfg)
	if err != nil {
		return err
	}
	logger.Info("sandboxd started", "version", version.Version, "agent", boot.AgentID)
	_ = d.Run(ctx)
	logger.Info("sandboxd stopping")
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
