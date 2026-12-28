package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func runInstall(args []string) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	configPath := fs.String("config", "/etc/agenthold/agenthold.yaml", "absolute configuration file path")
	unitDir := fs.String("unit-dir", "/etc/systemd/system", "systemd unit directory")
	unattended := fs.Bool("unattended-upgrades", false, "also install agenthold-upgrade.service and agenthold-upgrade.timer")
	nodeMode := fs.Bool("node", false, "install an edge node service (agenthold-node.service)")
	follow := fs.String("follow", "", "controller URL for unattended edge node upgrades (with --node --unattended-upgrades)")
	root := fs.String("root", "/opt/agenthold", "deployment root used by unattended upgrades")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("install accepts flags only")
	}
	if runtime.GOOS != "linux" {
		return fmt.Errorf("systemd installation requires Linux")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	var data string
	serviceName := "agenthold.service"
	if *nodeMode {
		serviceName = "agenthold-node.service"
		data, err = systemdNodeUnit(exe, *configPath)
	} else {
		data, err = systemdUnit(exe, *configPath)
	}
	if err != nil {
		return err
	}
	if _, err := os.Stat(*configPath); err != nil {
		return fmt.Errorf("configuration: %w", err)
	}
	if err := os.MkdirAll(*unitDir, 0o755); err != nil {
		return err
	}
	target := filepath.Join(*unitDir, serviceName)
	if err := writeUnitAtomic(target, data); err != nil {
		return err
	}
	fmt.Printf("Wrote %s\n", target)

	if *unattended {
		upSvc, upTimer, err := systemdUpgradeUnits(*root, *configPath, *nodeMode, *follow)
		if err != nil {
			return err
		}
		svcPath := filepath.Join(*unitDir, "agenthold-upgrade.service")
		timerPath := filepath.Join(*unitDir, "agenthold-upgrade.timer")
		if err := writeUnitAtomic(svcPath, upSvc); err != nil {
			return err
		}
		if err := writeUnitAtomic(timerPath, upTimer); err != nil {
			return err
		}
		fmt.Printf("Wrote %s\nWrote %s\nRun: systemctl daemon-reload && systemctl enable --now %s agenthold-upgrade.timer\n", svcPath, timerPath, serviceName)
		return nil
	}

	fmt.Printf("Run: systemctl daemon-reload && systemctl enable --now %s\n", serviceName)
	return nil
}

func writeUnitAtomic(target, data string) error {
	tmp, err := os.CreateTemp(filepath.Dir(target), ".agenthold-*.unit")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = tmp.Chmod(0o644); err == nil {
		_, err = io.WriteString(tmp, data)
	}
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), target)
}

func systemdUnit(exe, configPath string) (string, error) {
	for _, path := range []string{exe, configPath} {
		if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
			return "", fmt.Errorf("service paths must be absolute and contain no control characters")
		}
	}
	quote := func(value string) string {
		value = strings.ReplaceAll(value, "%", "%%")
		value = strings.ReplaceAll(value, "\\", "\\\\")
		value = strings.ReplaceAll(value, "\"", "\\\"")
		return "\"" + value + "\""
	}
	// KillMode=process keeps microVMs alive across controller restarts. The
	// driver adopts their recorded processes and persistent disks on startup.
	return "[Unit]\nDescription=agenthold controller and sandbox node\nAfter=network-online.target\nWants=network-online.target\n\n" +
		"[Service]\nType=simple\nUser=root\nExecStart=" + quote(exe) + "\nEnvironment=" + quote("AGENTHOLD_CONFIG="+configPath) + "\n" +
		"WorkingDirectory=/\nRestart=on-failure\nRestartSec=3\nTimeoutStopSec=20\nKillMode=process\nDelegate=yes\nUMask=0077\n\n" +
		"[Install]\nWantedBy=multi-user.target\n", nil
}

func systemdNodeUnit(exe, configPath string) (string, error) {
	for _, path := range []string{exe, configPath} {
		if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
			return "", fmt.Errorf("service paths must be absolute and contain no control characters")
		}
	}
	quote := systemdQuote
	return "[Unit]\nDescription=agenthold edge node (dials its controller, runs its agents)\nAfter=network-online.target\nWants=network-online.target\n\n" +
		"[Service]\nType=simple\nUser=root\nExecStart=" + quote(exe) + " node\nEnvironment=" + quote("AGENTHOLD_CONFIG="+configPath) + "\n" +
		"WorkingDirectory=/\nRestart=on-failure\nRestartSec=5\nTimeoutStopSec=20\nKillMode=process\nDelegate=yes\nUMask=0077\n\n" +
		"[Install]\nWantedBy=multi-user.target\n", nil
}

func systemdUpgradeUnits(root, configPath string, nodeMode bool, follow string) (service, timer string, err error) {
	for _, path := range []string{root, configPath} {
		if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
			return "", "", fmt.Errorf("service paths must be absolute and contain no control characters")
		}
	}
	if strings.ContainsAny(follow, "\x00\r\n") {
		return "", "", fmt.Errorf("follow URL must contain no control characters")
	}
	bin := filepath.Join(root, "current", "agenthold")
	args := []string{
		systemdQuote(bin),
		"upgrade",
		"--root", systemdQuote(root),
		"--config", systemdQuote(configPath),
	}
	if nodeMode {
		args = append(args, "--mode", "node")
		if follow != "" {
			args = append(args, "--follow", systemdQuote(follow))
		}
	} else {
		args = append(args, "--wait-idle", "10m", "--defer-if-busy")
	}
	service = "[Unit]\nDescription=agenthold unattended upgrade from GitHub Releases\nAfter=network-online.target\nWants=network-online.target\n\n" +
		"[Service]\nType=oneshot\nUser=root\nExecStart=" + strings.Join(args, " ") + "\n" +
		"EnvironmentFile=-/etc/agenthold/upgrade.env\nNice=10\nIOSchedulingClass=idle\n"
	timer = "[Unit]\nDescription=Check for and apply agenthold releases from GitHub Releases\n\n" +
		"[Timer]\nOnBootSec=5m\nOnUnitInactiveSec=15m\nRandomizedDelaySec=2m\nPersistent=true\n\n" +
		"[Install]\nWantedBy=timers.target\n"
	return service, timer, nil
}

func systemdQuote(value string) string {
	value = strings.ReplaceAll(value, "%", "%%")
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "\"", "\\\"")
	return "\"" + value + "\""
}
