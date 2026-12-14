package session

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/acpstore"
	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/store/db"
)

func (e *env) setAgentChoice(c Choice) {
	e.t.Helper()
	if err := e.st.SetAgentModel(context.Background(), db.SetAgentModelParams{Model: c.Model, ModelOptions: EncodeOptions(c.Options), UpdatedAt: time.Now().Unix(), ID: agentID}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) setSessionChoice(c Choice) {
	e.t.Helper()
	if err := e.m.SetSessionChoice(context.Background(), e.sid, c); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) catalog() Catalog {
	e.t.Helper()
	c, ok, err := e.m.Catalog(context.Background(), agentID)
	if err != nil || !ok {
		e.t.Fatalf("catalog: ok %v, err %v", ok, err)
	}
	return c
}

func TestModelCatalogCaptured(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if _, ok, _ := e.m.Catalog(context.Background(), agentID); ok {
		t.Fatal("catalog before the harness ever ran")
	}
	if r := e.ok("model"); r.text != "model=swift-1 effort=medium fast=off" {
		t.Fatalf("text %q", r.text)
	}
	c := e.catalog()
	mo, ok := c.ModelOption()
	if !ok || mo.Current != "swift-1" || len(mo.Values) != 4 || mo.Values[0].Group != "Fake Labs" || mo.Values[2].Group != "Other" {
		t.Fatalf("model option %+v", mo)
	}
	opts := c.ByModel["swift-1"]
	if len(opts) != 2 || opts[0].Kind != KindEffort || opts[1].Kind != KindToggle || len(opts[0].Values) != 3 {
		t.Fatalf("swift-1 options %+v", opts)
	}
	if c.Harness != "fake" || time.Since(c.SeenAt) > time.Minute {
		t.Fatalf("catalog %s %v", c.Harness, c.SeenAt)
	}
}

func TestPinnedHarnessPublishesCatalog(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ok("model")

	conn := newHarnessConn(e.m, agentID, &harness.Adapter{ID: "codex"}, nil)
	e.m.observeOptions(conn, "", []ConfigOption{{
		ID: "model", Kind: KindModel, Type: "select", Current: "gpt-test",
		Values: []ConfigValue{{Value: "gpt-test", Name: "GPT Test"}},
	}}, nil, true)
	if got := e.catalog().Harness; got != "fake" {
		t.Fatalf("primary catalog harness = %q", got)
	}
	c, ok := e.m.SharedCatalog(t.Context(), "codex")
	mo, hasModel := c.ModelOption()
	if !ok || !hasModel || mo.Current != "gpt-test" {
		t.Fatalf("shared Codex catalog = %+v", c)
	}
}

func TestAgentDefaultApplied(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.setAgentChoice(Choice{Model: "deep-1", Options: map[string]string{"effort": "max"}})
	if r := e.ok("model"); r.text != "model=deep-1 effort=max fast=off" || len(r.notices) != 0 {
		t.Fatalf("text %q, notices %q", r.text, r.notices)
	}
	// The catalog learned deep-1's options too.
	if opts := e.catalog().ByModel["deep-1"]; len(opts) != 1 || len(opts[0].Values) != 5 {
		t.Fatalf("deep-1 options %+v", opts)
	}
}

func TestSessionChoiceSwitchesMidSession(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ok("hello")
	e.setSessionChoice(Choice{Model: "swift-1", Options: map[string]string{"effort": "high", "fast": "on"}})
	if r := e.ok("model"); r.text != "model=swift-1 effort=high fast=on" {
		t.Fatalf("text %q", r.text)
	}
	// The session's choice wins over the agent's default.
	e.setAgentChoice(Choice{Model: "deep-1"})
	if r := e.ok("model"); r.text != "model=swift-1 effort=high fast=on" {
		t.Fatalf("text %q", r.text)
	}
	e.setSessionChoice(Choice{})
	if r := e.ok("model"); !strings.HasPrefix(r.text, "model=deep-1 ") {
		t.Fatalf("text %q", r.text)
	}
	if n := len(e.pids()); n != 1 {
		t.Fatalf("%d harness processes: switching must not restart the harness", n)
	}
}

func TestChoiceSurvivesHarnessRestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.setSessionChoice(Choice{Model: "deep-1", Options: map[string]string{"effort": "low"}})
	e.ok("hello")
	e.m.Disconnect(agentID) // the reloaded session starts on the harness default again
	if r := e.ok("model"); r.text != "model=deep-1 effort=low fast=off" {
		t.Fatalf("text %q", r.text)
	}
}

func TestModelSwitchRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.setSessionChoice(Choice{Model: "broken-1"})
	r := e.ok("model")
	if r.text != "model=swift-1 effort=medium fast=off" {
		t.Fatalf("text %q", r.text)
	}
	if len(r.notices) != 1 || !strings.Contains(r.notices[0], "refused to switch the model \"broken-1\": Broken 1 is not available on this plan") || !strings.Contains(r.notices[0], "uses Swift 1") {
		t.Fatalf("notices %q", r.notices)
	}
	// Said once per session, and the session keeps working.
	if r := e.ok("again"); len(r.notices) != 0 {
		t.Fatalf("notices %q", r.notices)
	}
}

func TestUnknownModelAndOption(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// An old free-text setting the harness does not list, and an effort the
	// model does not have: the turn runs on what the harness has.
	e.setAgentChoice(Choice{Model: "gone-0", Options: map[string]string{"effort": "max", "fast": "on"}})
	r := e.ok("model")
	if r.text != "model=swift-1 effort=medium fast=on" {
		t.Fatalf("text %q", r.text)
	}
	// The model is not refused in advance (aliases resolve in the harness):
	// the harness decides.
	if len(r.notices) != 2 || !strings.Contains(r.notices[0], `refused to switch the model "gone-0"`) || !strings.Contains(r.notices[1], `Effort: "max" is not available`) {
		t.Fatalf("notices %q", r.notices)
	}
}

func TestHarnessWithoutConfigOptions(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.script("no-config")
	// The agent default reaches the harness through its environment.
	e.setAgentChoice(Choice{Model: "deep-1"})
	if r := e.ok("model"); !strings.HasPrefix(r.text, "model=deep-1 ") || len(r.notices) != 0 {
		t.Fatalf("text %q, notices %q", r.text, r.notices)
	}
	e.setSessionChoice(Choice{Model: "tiny-1"})
	r := e.ok("model")
	if !strings.HasPrefix(r.text, "model=deep-1 ") || len(r.notices) != 1 || !strings.Contains(r.notices[0], "uses the agent's default model") {
		t.Fatalf("text %q, notices %q", r.text, r.notices)
	}
	// Recorded as "reported, no model option": a new default needs a restart.
	if c := e.catalog(); len(c.Options) != 0 {
		t.Fatalf("catalog %+v", c)
	}
	if e.m.LiveSwitchable(agentID) {
		t.Fatal("a harness without a model option is switchable")
	}
	e.setSessionChoice(Choice{})
	e.setAgentChoice(Choice{Model: "tiny-1"})
	e.m.Restart(agentID)
	if r := e.ok("model"); !strings.HasPrefix(r.text, "model=tiny-1 ") {
		t.Fatalf("after restart %q", r.text)
	}
}

func TestChoiceNeverSetsMode(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// A prompt-only user must not switch the harness's permission mode
	// through a model choice: only effort and toggles are ever set.
	e.setSessionChoice(Choice{Model: "swift-1", Options: map[string]string{"mode": "bypass", "effort": "high"}})
	if r := e.ok("mode"); r.text != "mode=default" {
		t.Fatalf("text %q", r.text)
	}
	if r := e.ok("model"); r.text != "model=swift-1 effort=high fast=off" {
		t.Fatalf("text %q", r.text)
	}
}

func TestClearingRevertsToHarnessDefaults(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.setSessionChoice(Choice{Model: "swift-1", Options: map[string]string{"effort": "low", "fast": "on"}})
	if r := e.ok("model"); r.text != "model=swift-1 effort=low fast=on" {
		t.Fatalf("text %q", r.text)
	}
	// Fast mode removed from the choice: off again.
	e.setSessionChoice(Choice{Model: "swift-1", Options: map[string]string{"effort": "low"}})
	if r := e.ok("model"); r.text != "model=swift-1 effort=low fast=off" {
		t.Fatalf("text %q", r.text)
	}
	e.setSessionChoice(Choice{Model: "deep-1", Options: map[string]string{"effort": "max"}})
	e.ok("model")
	// Nothing chosen: the model and options a fresh session starts with.
	e.setSessionChoice(Choice{})
	if r := e.ok("model"); r.text != "model=swift-1 effort=medium fast=off" {
		t.Fatalf("text %q", r.text)
	}
}

func setTimeout(t *testing.T, v *time.Duration, d time.Duration) {
	old := *v
	*v = d
	t.Cleanup(func() { *v = old })
}

func TestSetHangsKeepsTheTurn(t *testing.T) {
	setTimeout(t, &setOptionTimeout, 150*time.Millisecond)
	e := newEnv(t)
	e.ok("hello")
	e.script("session/set_config_option hang")
	e.setSessionChoice(Choice{Model: "deep-1"})
	r := e.ok("model")
	if r.text != "model=swift-1 effort=medium fast=off" || len(r.notices) != 1 || !strings.Contains(r.notices[0], "did not answer") {
		t.Fatalf("text %q, notices %q", r.text, r.notices)
	}
	// Given up for this connection: not tried (and waited for) again — no second timeout notice.
	if r := e.ok("model"); r.text != "model=swift-1 effort=medium fast=off" || len(r.notices) != 0 {
		t.Fatalf("text %q, notices %q", r.text, r.notices)
	}
	if n := len(e.pids()); n != 1 {
		t.Fatalf("%d harness processes: a hung switch must not restart the harness", n)
	}
	// A new connection tries again.
	e.m.Disconnect(agentID)
	if r := e.ok("model"); !strings.HasPrefix(r.text, "model=deep-1 ") {
		t.Fatalf("after reconnect %q", r.text)
	}
}

func TestCatalogBounded(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 300)
	vals := acp.SessionConfigSelectOptionsUngrouped{}
	for i := range 600 {
		vals = append(vals, acp.SessionConfigSelectOption{Value: acp.SessionConfigValueId(fmt.Sprint(i)), Name: long})
	}
	vals = append(vals, acp.SessionConfigSelectOption{Value: acp.SessionConfigValueId(long), Name: "too long"})
	in := []acp.SessionConfigOption{}
	for i := range 30 {
		in = append(in, acp.SessionConfigOption{Select: &acp.SessionConfigOptionSelect{
			Id: acp.SessionConfigId(fmt.Sprint("o", i)), Name: long, Type: "select", CurrentValue: "0",
			Options: acp.SessionConfigSelectOptions{Ungrouped: &vals},
		}})
	}
	out := fromACP(in)
	if len(out) != maxOptions || len(out[0].Values) != maxValues || len(out[0].Name) != maxString || len(out[0].Values[0].Name) != maxString {
		t.Fatalf("%d options, %d values, name %d", len(out), len(out[0].Values), len(out[0].Name))
	}
}

func TestModelProbeDescribesEveryModel(t *testing.T) {
	setTimeout(t, &probeIdle, 100*time.Millisecond)
	e := newEnv(t)
	e.m.SetModelProbe(true)
	e.ok("hello") // the harness has only described swift-1 (the current model)
	waitFor(t, "every model described", func() bool {
		c, ok, _ := e.m.Catalog(context.Background(), agentID)
		if !ok {
			return false
		}
		_, deep := c.ByModel["deep-1"]
		_, tiny := c.ByModel["tiny-1"]
		return deep && tiny
	})
	c := e.catalog()
	if opts := c.ByModel["deep-1"]; len(opts) != 1 || opts[0].Kind != KindEffort || len(opts[0].Values) != 5 {
		t.Fatalf("deep-1 options %+v", opts)
	}
	if opts := c.ByModel["tiny-1"]; opts == nil || len(opts) != 0 {
		t.Fatalf("tiny-1 has no options, got %+v", opts)
	}
	// broken-1 refuses to be selected: not described, not tried again.
	if _, ok := c.ByModel["broken-1"]; ok {
		t.Fatal("a refused model has options")
	}
	// The probe used a session of its own: the conversation did not move and
	// the harness's defaults are those of its first session.
	if r := e.ok("model"); r.text != "model=swift-1 effort=medium fast=off" || len(r.notices) != 0 {
		t.Fatalf("text %q, notices %q", r.text, r.notices)
	}
	if c.Defaults["model"] != "swift-1" || c.Defaults["effort"] != "medium" {
		t.Fatalf("defaults %v", c.Defaults)
	}
	if n := len(e.pids()); n != 1 {
		t.Fatalf("%d harness processes", n)
	}
}

func TestModelProbeOffByDefault(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ok("hello")
	if err := e.m.ProbeModels(context.Background(), agentID); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.catalog().ByModel["deep-1"]; !ok {
		t.Fatal("an explicit probe describes the models")
	}
}

func TestModelProbeYieldsToTurns(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ok("hello")
	sub := e.startAndWait("slow 20")
	// A turn uses the harness: nothing is probed.
	if err := e.m.ProbeModels(context.Background(), agentID); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.catalog().ByModel["deep-1"]; ok {
		t.Fatal("probed while a turn runs")
	}
	if err := e.m.Cancel(context.Background(), e.sid); err != nil {
		t.Fatal(err)
	}
	e.wait(sub, 5*time.Second)
}

func TestEffortInModelIdsIsSplit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.script("effort-in-model")
	e.ok("hello")
	c := e.catalog()
	mo, _ := c.ModelOption()
	var ids []string
	for _, v := range mo.Values {
		ids = append(ids, v.Value)
	}
	if strings.Join(ids, " ") != "swift-1 deep-1 tiny-1 broken-1" || mo.Current != "swift-1" {
		t.Fatalf("model option %q current %q", ids, mo.Current)
	}
	if mo.Values[0].Name != "Swift 1" {
		t.Fatalf("name %q", mo.Values[0].Name)
	}
	var levels []string
	for _, o := range c.ByModel["deep-1"] {
		if o.ID != VariantEffortID || o.Kind != KindEffort {
			t.Fatalf("option %+v", o)
		}
		for _, v := range o.Values {
			levels = append(levels, v.Value)
		}
	}
	if strings.Join(levels, " ") != "low medium high xhigh max" {
		t.Fatalf("deep-1 efforts %q", levels)
	}
	if opts, ok := c.ByModel["tiny-1"]; !ok || len(opts) != 0 {
		t.Fatalf("tiny-1 %+v", c.ByModel["tiny-1"])
	}
	// The choice is one model id on the harness.
	e.setSessionChoice(Choice{Model: "deep-1", Options: map[string]string{VariantEffortID: "xhigh"}})
	if r := e.ok("model"); r.text != "model=deep-1 effort=xhigh fast=off" || len(r.notices) != 0 {
		t.Fatalf("text %q, notices %q", r.text, r.notices)
	}
	e.setSessionChoice(Choice{Model: "deep-1", Options: map[string]string{VariantEffortID: "nope"}})
	r := e.ok("model")
	if !strings.HasPrefix(r.text, "model=deep-1 ") || len(r.notices) != 1 || !strings.Contains(r.notices[0], `"nope" is not available`) {
		t.Fatalf("text %q, notices %q", r.text, r.notices)
	}
	// Nothing to probe: the catalog knew the efforts from the start.
	if err := e.m.ProbeModels(context.Background(), agentID); err != nil {
		t.Fatal(err)
	}
}

func TestSplitVariantsNeedsTwoLevels(t *testing.T) {
	t.Parallel()
	mo := ConfigOption{ID: "model", Kind: KindModel, Type: "select", Current: "a/high", Values: []ConfigValue{
		{Value: "a/high", Name: "A"}, {Value: "b/low", Name: "B"}, {Value: "b/medium", Name: "B"},
	}}
	s, ok := splitVariants(mo)
	if !ok {
		t.Fatal("not split")
	}
	if _, isBase := s.efforts["a"]; isBase {
		t.Fatal("a model with one effort-like suffix is taken apart")
	}
	v := s.view()
	if len(v.Values) != 2 || v.Values[0].Value != "a/high" || v.Values[1].Value != "b" || v.Current != "a/high" {
		t.Fatalf("view %+v", v)
	}
	if got, ok := s.compose("b", "medium", "", "a/high"); got != "b/medium" || !ok {
		t.Fatalf("compose %q %v", got, ok)
	}
	if got, ok := s.compose("b", "", "", "b/medium"); got != "b/medium" || !ok {
		t.Fatalf("compose keeps the current variant: %q %v", got, ok)
	}
	if got, ok := s.compose("b", "max", "", "a/high"); got != "b/medium" || ok {
		t.Fatalf("compose %q %v", got, ok)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUnchosenTogglesGoOffByName(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// Claude Code lists fast mode as on, off, and every model has it here.
	e.script("fast-on-first", "fast-everywhere")
	e.ok("hello")
	c := e.catalog()
	fast := c.ByModel["swift-1"][1]
	if fast.ID != "fast" || fast.Kind != KindToggle || fast.Values[0].Value != "on" {
		t.Fatalf("fast option %+v", fast)
	}
	if off, on, ok := fast.OffOn(); !ok || off != "off" || on != "on" {
		t.Fatalf("off/on %q %q %v", off, on, ok)
	}
	// Turn it on, then choose another model without saying anything about
	// fast mode: it is off, not the first listed value.
	e.setSessionChoice(Choice{Model: "swift-1", Options: map[string]string{"fast": "on"}})
	if r := e.ok("model"); !strings.HasSuffix(r.text, "fast=on") {
		t.Fatalf("text %q", r.text)
	}
	e.setSessionChoice(Choice{Model: "deep-1"})
	if r := e.ok("model"); !strings.HasPrefix(r.text, "model=deep-1 ") || !strings.HasSuffix(r.text, "fast=off") {
		t.Fatalf("text %q", r.text)
	}
	// No choice at all: the harness's defaults, fast mode off.
	e.setSessionChoice(Choice{})
	if r := e.ok("model"); r.text != "model=swift-1 effort=medium fast=off" {
		t.Fatalf("text %q", r.text)
	}
}

func TestUltracodeIsNeverExposedOrSet(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.script("ultracode")
	e.ok("hello")
	c := e.catalog()
	for model, opts := range c.ByModel {
		for _, o := range opts {
			if o.ID == "ultracode" {
				t.Fatalf("ultracode offered for %s", model)
			}
		}
	}
	for _, o := range c.Options {
		if o.ID == "ultracode" && o.Picker() {
			t.Fatalf("ultracode is a picker option: %+v", o)
		}
	}
	e.setSessionChoice(Choice{Model: "swift-1", Options: map[string]string{"ultracode": "on", "effort": "high"}})
	if r := e.ok("ultracode"); r.text != "ultracode=off" {
		t.Fatalf("text %q", r.text)
	}
	if r := e.ok("model"); r.text != "model=swift-1 effort=high fast=off" {
		t.Fatalf("text %q", r.text)
	}
}

func TestToggleKinds(t *testing.T) {
	t.Parallel()
	onOff := []ConfigValue{{Value: "on"}, {Value: "off"}}
	for _, tc := range []struct {
		o    ConfigOption
		want string
	}{
		{ConfigOption{ID: "fast", Category: "model_config", Type: "select", Values: onOff}, KindToggle},
		{ConfigOption{ID: "fast-mode", Category: "model_config", Type: "select", Values: onOff}, KindToggle},
		{ConfigOption{ID: "fast", Type: "boolean"}, KindToggle},
		// Same shape and category as fast mode, but not a model setting.
		{ConfigOption{ID: "ultracode", Category: "model_config", Type: "select", Values: onOff}, ""},
		{ConfigOption{ID: "ultracode", Category: "model_config", Type: "boolean"}, ""},
		// Fast mode that is not clearly on and off is not guessed at.
		{ConfigOption{ID: "fast", Type: "select", Values: []ConfigValue{{Value: "a"}, {Value: "b"}}}, ""},
	} {
		if got := kindOf(tc.o); got != tc.want {
			t.Errorf("kindOf(%s %s) = %q, want %q", tc.o.ID, tc.o.Type, got, tc.want)
		}
	}
	// A catalog stored before the limit may carry ultracode as a toggle: it
	// is still no picker option.
	if (ConfigOption{ID: "ultracode", Kind: KindToggle}).Picker() {
		t.Fatal("a stored ultracode toggle is a picker option")
	}
}

func TestEffortWithAgentDefaultModelOnVariantHarness(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.script("effort-in-model")
	// The effort of the default model (no model chosen) is not dropped.
	e.setAgentChoice(Choice{Options: map[string]string{VariantEffortID: "low"}})
	e.ok("hello")
	if r := e.ok("model"); r.text != "model=swift-1 effort=low fast=off" || len(r.notices) != 0 {
		t.Fatalf("text %q, notices %q", r.text, r.notices)
	}
	// An effort the default model lacks: a notice, not silence.
	e.setAgentChoice(Choice{Options: map[string]string{VariantEffortID: "max"}})
	r := e.ok("model")
	if len(r.notices) != 1 || !strings.Contains(r.notices[0], `"max" is not available`) {
		t.Fatalf("text %q, notices %q", r.text, r.notices)
	}
}

func TestProbeRemembersEveryModelItTried(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ok("hello")
	sessions := func() int {
		m, _ := filepath.Glob(filepath.Join(e.home, ".fakeagent", "sessions", "*.json"))
		return len(m)
	}
	if err := e.m.ProbeModels(context.Background(), agentID); err != nil {
		t.Fatal(err)
	}
	c := e.catalog()
	// Models that answered (also with no options, like tiny-1) are described
	// in the catalog; broken-1 refuses to be selected and is remembered as
	// tried instead.
	for _, id := range []string{"deep-1", "tiny-1"} {
		if _, ok := c.ByModel[id]; !ok {
			t.Fatalf("%s not described: %v", id, c.ByModel)
		}
	}
	if c.Probed["broken-1"] == 0 {
		t.Fatalf("broken-1 not recorded as tried: %v", c.Probed)
	}
	if _, ok := c.ByModel["broken-1"]; ok {
		t.Fatal("a refused model has options")
	}
	// Nothing left to try: no further session, in this process or after a
	// restart (the record is in the catalog).
	n := sessions()
	if err := e.m.ProbeModels(context.Background(), agentID); err != nil {
		t.Fatal(err)
	}
	e.m.Disconnect(agentID)
	e.ok("hello again")
	if err := e.m.ProbeModels(context.Background(), agentID); err != nil {
		t.Fatal(err)
	}
	// The restarted harness loads the conversation's session; the probes
	// started no session.
	if got := sessions(); got != n {
		t.Fatalf("%d sessions after probing again, want %d", got, n)
	}
}

func TestProbeOnlyForAdaptersThatAllowIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	now := time.Now().Unix()
	// Run the fake agent as a local ACP harness, whose adapter disables probing.
	const harnessID = "loc_no_probe"
	if err := e.st.CreateCustomHarness(ctx, db.CreateCustomHarnessParams{
		ID: harnessID, OwnerID: "u_1", Kind: "local", Name: "Local test harness",
		Command: fakeBin, ArgsJson: "[]", EnvJson: "{}", CustomModelsJson: "[]",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetAgentHarness(ctx, db.SetAgentHarnessParams{
		Harness: harnessID, UpdatedAt: now, ID: agentID,
	}); err != nil {
		t.Fatal(err)
	}
	e.m.SetResolver(&acpstore.Resolver{Store: e.st})
	e.ok("hello")
	if err := e.m.ProbeModels(ctx, agentID); err != nil {
		t.Fatal(err)
	}
	c := e.catalog()
	if c.Harness != harnessID {
		t.Fatalf("catalog harness = %q, want %q", c.Harness, harnessID)
	}
	if _, ok := c.ByModel["deep-1"]; ok || len(c.Probed) != 0 {
		t.Fatalf("probed %v / %v", c.ByModel["deep-1"], c.Probed)
	}
}

func TestProbeDoesNotReplaceTheReportedState(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ok("hello") // the session is on swift-1
	if err := e.m.ProbeModels(context.Background(), agentID); err != nil {
		t.Fatal(err)
	}
	// The probe session ended on some other model: the catalog's report is
	// still the conversation's session.
	mo, _ := e.catalog().ModelOption()
	if mo.Current != "swift-1" {
		t.Fatalf("catalog current model %q after the probe", mo.Current)
	}
	// A late update for the finished probe session is ignored.
	e.m.mu.Lock()
	conn := e.m.conns[connKey{agentID: agentID, harness: "fake"}]
	e.m.mu.Unlock()
	if conn.tracks("fs-probe-gone") {
		t.Fatal("an unknown session is tracked")
	}
	conn.mu.Lock()
	n := len(conn.config)
	conn.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d sessions' options kept after the probe, want 1", n)
	}
}

func TestRefusal(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		err  error
		want string
	}{
		// codex-acp 2.6.0 over its usage limit.
		{&acp.RequestError{Code: -32603, Message: "Internal error", Data: map[string]any{
			"codexErrorInfo": "usageLimitExceeded", "message": "You’ve hit your usage limit. Try again at Nov 22nd, 2026 11:30 AM.",
		}}, "You’ve hit your usage limit. Try again at Nov 22nd, 2026 11:30 AM."},
		// claude-agent-acp 0.107 after a rejected request.
		{&acp.RequestError{Code: -32603, Message: "Internal error: API Error: Request rejected (429) · This request would exceed your account's rate limit.", Data: map[string]any{
			"errorKind": "rate_limit",
		}}, "API Error: Request rejected (429) · This request would exceed your account's rate limit."},
		{&acp.RequestError{Code: -32603, Message: "Internal error", Data: map[string]any{"error": "model not found"}}, "model not found"},
		{&acp.RequestError{Code: -32602, Message: "Invalid params", Data: "unknown session"}, "unknown session"},
		{&acp.RequestError{Code: -32603, Message: "Internal error"}, "Internal error"},
		{fmt.Errorf("plain"), "plain"},
		// The more specific text wins.
		{&acp.RequestError{Code: -32603, Message: "Codex failed: rate limited (try again in 5m)", Data: map[string]any{"message": "rate limited"}}, "Codex failed: rate limited (try again in 5m)"},
		{&acp.RequestError{Code: -32603, Message: "Something broke", Data: map[string]any{"message": "disk full"}}, "disk full"},
		// Data that is not a string.
		{&acp.RequestError{Code: -32603, Message: "Internal error", Data: map[string]any{"error": map[string]any{"message": "nested reason"}}}, "nested reason"},
		{&acp.RequestError{Code: -32603, Message: "Something broke", Data: 42}, "Something broke"},
		{&acp.RequestError{Code: -32603, Message: "Something broke", Data: []any{"x"}}, "Something broke"},
		{&acp.RequestError{Code: -32603, Message: "Internal error", Data: map[string]any{"message": 7}}, "Internal error"},
		// Whitespace is collapsed.
		{&acp.RequestError{Code: -32603, Message: "Internal error", Data: map[string]any{"message": "line one\n\n  line\ttwo  "}}, "line one line two"},
		{fmt.Errorf("  spaced\nout "), "spaced out"},
	} {
		if got := refusal(c.err); got != c.want {
			t.Errorf("refusal(%v) = %q, want %q", c.err, got, c.want)
		}
	}
	// Nothing to say: never empty, err's own text instead.
	if got := refusal(&acp.RequestError{Code: -32603}); got == "" || got != (&acp.RequestError{Code: -32603}).Error() {
		t.Errorf("empty error: %q", got)
	}
	if got := refusal(&acp.RequestError{Code: -32603, Data: map[string]any{"message": "  "}}); got == "" {
		t.Error("blank data message: empty refusal")
	}
	// Long text is cut, at a rune boundary.
	long := strings.Repeat("ä", 3000)
	got := refusal(&acp.RequestError{Code: -32603, Message: "Internal error", Data: map[string]any{"message": long}})
	if len(got) > refusalMax+len("…") || !strings.HasSuffix(got, "…") || !utf8.ValidString(got) {
		t.Errorf("long refusal: %d bytes, valid %v", len(got), utf8.ValidString(got))
	}
}

func TestRefreshModels(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if _, ok, _ := e.m.Catalog(context.Background(), agentID); ok {
		t.Fatal("catalog exists before refresh")
	}
	if err := e.m.RefreshModels(context.Background(), agentID, ""); err != nil {
		t.Fatalf("RefreshModels: %v", err)
	}
	c := e.catalog()
	mo, ok := c.ModelOption()
	if !ok || len(mo.Values) != 4 || mo.Current != "swift-1" {
		t.Fatalf("refreshed catalog = %+v", c)
	}
	// Force-refreshing updates SeenAt even when the model list did not change.
	if err := e.st.UpsertModelCatalog(context.Background(), db.UpsertModelCatalogParams{
		AgentID: agentID, Harness: "fake", Data: `{"options":[{"id":"model","name":"Model","category":"model","kind":"model","type":"select","current":"swift-1","values":[{"value":"swift-1","name":"Swift 1"}]}],"byModel":{}}`, SeenAt: 100,
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.m.RefreshModels(context.Background(), agentID, ""); err != nil {
		t.Fatalf("second RefreshModels: %v", err)
	}
	c2 := e.catalog()
	mo2, ok := c2.ModelOption()
	if !ok || len(mo2.Values) != 4 || c2.SeenAt.Unix() <= 100 {
		t.Fatalf("catalog after second refresh: seenAt=%v models=%d", c2.SeenAt, len(mo2.Values))
	}
}

func TestCodexTurnRefreshesModels(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()

	var listCalls int
	go func() {
		br := bufio.NewReader(srv)
		write := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = srv.Write(append(b, '\n'))
		}
		for {
			line, err := br.ReadBytes('\n')
			if err != nil {
				return
			}
			var msg jsonRPCMessage
			if json.Unmarshal(line, &msg) != nil || msg.Method == "" {
				continue
			}
			switch msg.Method {
			case "initialize":
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"version": "0.171.0"}})
			case "model/list":
				listCalls++
				models := []map[string]any{
					{"model": "gpt-6.2-sol", "displayName": "GPT-6.2-Sol", "isDefault": true, "defaultReasoningEffort": "medium", "supportedReasoningEfforts": []map[string]any{{"reasoningEffort": "medium"}}},
				}
				if listCalls >= 2 {
					models = append(models, map[string]any{
						"model": "gpt-6.3-astra", "displayName": "GPT-6.3-Astra", "defaultReasoningEffort": "high", "supportedReasoningEfforts": []map[string]any{{"reasoningEffort": "high"}},
					})
				}
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"data": models}})
			case "thread/start":
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"thread": map[string]any{"id": "thr_1"}}})
			case "turn/start":
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"turn": map[string]any{"id": "turn_1"}}})
				write(map[string]any{"jsonrpc": "2.0", "method": "item/agentMessage/delta", "params": map[string]any{"threadId": "thr_1", "delta": "hi"}})
				write(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"threadId": "thr_1", "turn": map[string]any{"id": "turn_1", "status": "completed"}}})
			}
		}
	}()

	ts, err := e.m.wake(t.Context(), agentID, nil)
	if err != nil {
		t.Fatalf("wake: %v", err)
	}
	ad := &harness.Adapter{ID: "codex", Name: "Codex", Protocol: harness.ProtocolCodex}
	conn := newHarnessConn(e.m, agentID, ad, ts)
	proto := newCodexProtoClientRW(conn, cli)
	defer proto.Close()
	conn.proto = proto
	conn.home = e.home
	initResp, initOpts, initByModel, err := proto.Initialize(t.Context())
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	conn.init = initResp
	e.m.observeOptions(conn, "", initOpts, initByModel, true)
	e.m.mu.Lock()
	e.m.conns[connKey{agentID: agentID, harness: "codex"}] = conn
	e.m.mu.Unlock()

	if err := e.m.SetSessionHarness(t.Context(), e.sid, "codex"); err != nil {
		t.Fatalf("SetSessionHarness: %v", err)
	}
	// Before the turn: only gpt-6.2-sol is in the catalog.
	before, ok := e.m.SharedCatalog(t.Context(), "codex")
	if !ok {
		t.Fatal("missing initial codex catalog")
	}
	if mo, _ := before.ModelOption(); mo.Has("gpt-6.3-astra") {
		t.Fatalf("unexpected model before turn: %+v", mo.Values)
	}

	// Sending one message refreshes models before turn_end.
	if r := e.ok("hello"); r.text != "hi" {
		t.Fatalf("turn text = %q", r.text)
	}
	after, ok := e.m.SharedCatalog(t.Context(), "codex")
	if !ok {
		t.Fatal("missing refreshed codex catalog")
	}
	if mo, _ := after.ModelOption(); !mo.Has("gpt-6.3-astra") {
		t.Fatalf("gpt-6.3-astra missing after turn: %+v", mo.Values)
	}

	// Explicit RefreshModels removes Codex's on-disk models_cache.json before
	// calling model/list so Codex fetches fresh models from OpenAI.
	cacheFile := filepath.Join(e.home, ".codex", "models_cache.json")
	if err := os.MkdirAll(filepath.Dir(cacheFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cacheFile, []byte(`{"models":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.m.RefreshModels(t.Context(), agentID, "codex"); err != nil {
		t.Fatalf("RefreshModels(codex): %v", err)
	}
	if _, err := os.Stat(cacheFile); !os.IsNotExist(err) {
		t.Fatalf("expected .codex/models_cache.json to be removed on refresh, stat err=%v", err)
	}
}
