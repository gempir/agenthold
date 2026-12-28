package main

import (
	"strings"
	"testing"
)

func TestSystemdUnit(t *testing.T) {
	unit, err := systemdUnit("/opt/my app/agenthold", "/etc/agenthold/100%.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`ExecStart="/opt/my app/agenthold"`, `Environment="AGENTHOLD_CONFIG=/etc/agenthold/100%%.yaml"`, "KillMode=process", "Delegate=yes"} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit missing %q: %s", want, unit)
		}
	}
	for _, path := range []string{"relative.yaml", "/etc/config\nExecStart=/bad", "/etc/config\x00"} {
		if _, err := systemdUnit("/usr/local/bin/agenthold", path); err == nil {
			t.Errorf("accepted path %q", path)
		}
	}
}

func TestSystemdUpgradeUnits(t *testing.T) {
	svc, timer, err := systemdUpgradeUnits("/opt/agenthold", "/etc/agenthold/agenthold.yaml", false, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"/opt/agenthold/current/agenthold" upgrade`, `--wait-idle 10m --defer-if-busy`, `Nice=10`} {
		if !strings.Contains(svc, want) {
			t.Errorf("controller upgrade service missing %q: %s", want, svc)
		}
	}
	if !strings.Contains(timer, "OnUnitInactiveSec=15m") {
		t.Errorf("timer unexpected: %s", timer)
	}

	nodeSvc, _, err := systemdUpgradeUnits("/opt/agenthold", "/etc/agenthold/node.yaml", true, "https://agents.example.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`--mode node`, `--follow "https://agents.example.com"`} {
		if !strings.Contains(nodeSvc, want) {
			t.Errorf("node upgrade service missing %q: %s", want, nodeSvc)
		}
	}
}
