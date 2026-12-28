package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gempir/agenthold/internal/config"
	"github.com/gempir/agenthold/internal/upgrade"
)

func runUpgrade(args []string) error {
	fs := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	configPath := fs.String("config", os.Getenv("AGENTHOLD_CONFIG"), "agenthold YAML config path (optional; used for data_dir, listen, assets_url)")
	repo := fs.String("repo", upgrade.DefaultRepo, "GitHub repository (owner/repo)")
	channel := fs.String("channel", string(upgrade.ChannelStable), "release channel: stable or prerelease")
	targetVersion := fs.String("version", "", "explicit semver release tag (for example v0.7.0)")
	follow := fs.String("follow", "", "controller base URL to follow (edge node mode)")
	mode := fs.String("mode", string(upgrade.ModeController), "service mode: controller or node")
	root := fs.String("root", upgrade.DefaultRoot, "deployment root directory holding releases/ and current")
	dataDir := fs.String("data-dir", "", "agenthold data directory (defaults to config data_dir or /var/lib/agenthold)")
	service := fs.String("service", "", "systemd service unit name (defaults to agenthold.service or agenthold-node.service)")
	healthURL := fs.String("health", "", "controller health base URL (defaults to local listen address or http://127.0.0.1:8080)")
	assetsURL := fs.String("assets-url", "", "optional /dl/ asset mirror URL (checked before GitHub Releases)")
	bootstrap := fs.Bool("bootstrap", false, "install the first release under --root without requiring a running service")
	checkOnly := fs.Bool("check", false, "check whether a newer release is available without changing anything")
	stageOnly := fs.Bool("stage-only", false, "download and verify binary and guest assets without restarting")
	skipAssets := fs.Bool("skip-assets", false, "skip pre-staging guest assets (background startup updater will fetch them)")
	waitIdle := fs.Duration("wait-idle", 0, "wait up to this long for active turns/builds to finish before restarting")
	deferIfBusy := fs.Bool("defer-if-busy", false, "if still busy after --wait-idle, leave release staged and exit 0")
	healthTimeout := fs.Duration("timeout", 5*time.Minute, "how long to wait for the upgraded service to become healthy")
	prune := fs.Bool("prune", true, "prune old releases and unreferenced guest assets after a healthy switch")
	asJSON := fs.Bool("json", false, "print the result as JSON")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("upgrade accepts flags only")
	}

	opts := upgrade.Options{
		Repo:             *repo,
		Channel:          upgrade.Channel(*channel),
		TargetVersion:    strings.TrimSpace(*targetVersion),
		FollowController: strings.TrimSpace(*follow),
		Mode:             upgrade.Mode(*mode),
		Root:             *root,
		DataDir:          strings.TrimSpace(*dataDir),
		Service:          strings.TrimSpace(*service),
		HealthURL:        strings.TrimSpace(*healthURL),
		AssetsURL:        strings.TrimSpace(*assetsURL),
		Bootstrap:        *bootstrap,
		CheckOnly:        *checkOnly,
		StageOnly:        *stageOnly,
		SkipAssets:       *skipAssets,
		WaitIdle:         *waitIdle,
		DeferIfBusy:      *deferIfBusy,
		HealthTimeout:    *healthTimeout,
		Prune:            *prune,
		Log:              slog.New(slog.NewTextHandler(os.Stderr, nil)),
	}

	// Load optional config file to inherit data_dir, listen address, and assets_url.
	if cfgFile := strings.TrimSpace(*configPath); cfgFile != "" {
		if raw, err := os.ReadFile(cfgFile); err == nil {
			cfg := &config.Config{}
			if err := config.Parse(raw, cfg); err == nil {
				config.ApplyDefaults(cfg)
				if opts.DataDir == "" && cfg.DataDir != "" {
					opts.DataDir = cfg.DataDir
				}
				if opts.AssetsURL == "" {
					if cfg.Sandbox.Firecracker.AssetsURL != "" {
						opts.AssetsURL = cfg.Sandbox.Firecracker.AssetsURL
					} else if cfg.Sandbox.Firecracker.BaseURL != "" {
						opts.AssetsURL = cfg.Sandbox.Firecracker.BaseURL
					}
				}
				if opts.HealthURL == "" && cfg.Listen != "" {
					opts.HealthURL = localHealthURL(cfg.Listen)
				}
			}
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res, err := upgrade.Run(ctx, opts)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	switch res.Action {
	case "up_to_date":
		fmt.Printf("Already up to date (%s)\n", res.CurrentVersion)
	case "update_available":
		fmt.Printf("Update available: %s -> %s\n", displayVersion(res.CurrentVersion), res.TargetVersion)
	case "staged":
		fmt.Printf("Staged %s in %s (service not restarted)\n", res.TargetVersion, res.ReleaseDir)
	case "bootstrapped":
		fmt.Printf("Bootstrapped %s in %s\n", res.TargetVersion, res.ReleaseDir)
	case "deferred_busy":
		fmt.Printf("Staged %s; controller is busy, deferring restart to next run\n", res.TargetVersion)
	case "upgraded":
		fmt.Printf("Upgraded %s -> %s\n", displayVersion(res.CurrentVersion), res.TargetVersion)
	case "skipped_non_semver":
		fmt.Printf("Controller runs non-semver release %s; skipping\n", res.TargetVersion)
	case "locked":
		fmt.Println("Another upgrade is already running")
	default:
		fmt.Printf("%s (%s -> %s)\n", res.Action, displayVersion(res.CurrentVersion), res.TargetVersion)
	}
	return nil
}

func displayVersion(v string) string {
	if v == "" {
		return "none"
	}
	return v
}

func localHealthURL(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		return upgrade.DefaultHealthURL
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}
