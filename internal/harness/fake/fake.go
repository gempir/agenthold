// Package fake registers the scripted test harness (cmd: internal/harness/fakeagent).
package fake

import (
	"strconv"
	"time"

	"github.com/gempir/agenthold/internal/harness"
)

var slowStep time.Duration

var adapter = &harness.Adapter{
	ID:              "fake",
	Name:            "Scripted test agent",
	Command:         []string{"/opt/agenthold/fakeagent"},
	CredentialPaths: []string{".fakeagent/credentials"},
	SkillsDir:       ".fakeagent/skills",
	Env: func(c harness.Config) map[string]string {
		var env map[string]string
		if c.Model != "" {
			env = map[string]string{"FAKEAGENT_MODEL": c.Model}
		}
		if slowStep > 0 {
			if env == nil {
				env = map[string]string{}
			}
			env["FAKEAGENT_SLOW_MS"] = strconv.FormatInt(slowStep.Milliseconds(), 10)
		}
		return env
	},
	FallbackModels: []harness.Model{{ID: "swift-1", Name: "Swift 1", Group: "Fake Labs"}},
	// Side-effect-free, so the model probe may run against it.
	ProbeModels: true,
	// Like Codex's "api-key": the client may call it on its own.
	AutoAuthenticate: []string{"fake-key"},
	// It is not in the image: keep it out of production listings.
	Hidden: true,
	Login:  logins{},
}

func init() { harness.Register(adapter) }

// SetCommand points the adapter at a local build of the fake agent. Call it
// before any harness starts (TestMain, server startup).
func SetCommand(path string) { adapter.Command = []string{path} }

// SetSlowStep sets the delay between chunks of "slow N" prompts (default 200ms).
// Call from TestMain before harnesses start.
func SetSlowStep(d time.Duration) { slowStep = d }
