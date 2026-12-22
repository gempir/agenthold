package session

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/store/db"
)

// Models and their options reach the client as ACP session config options
// (session/new, session/load and session/resume answers, config_option_update
// notifications, session/set_config_option answers). All three harnesses
// advertise a "model" option (category "model"), a reasoning effort option
// (category "thought_level") and, for some models, a fast mode toggle; the
// options of a model are only known while it is the current one.

// Option kinds the model picker shows. Other config options (session mode,
// collaboration mode, ...) are not model settings and are left alone.
const (
	KindModel  = "model"
	KindEffort = "effort"
	KindToggle = "toggle"
)

// ConfigOption is a harness's session config option, as stored and served.
type ConfigOption struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Category    string        `json:"category,omitempty"`
	Kind        string        `json:"kind,omitempty"`
	Type        string        `json:"type"` // "select" or "boolean"
	Current     string        `json:"current"`
	Values      []ConfigValue `json:"values,omitempty"`
}

// ConfigValue is one value of a select option.
type ConfigValue struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Group       string `json:"group,omitempty"`
}

// Has reports whether v is a value of the option.
func (o ConfigOption) Has(v string) bool {
	if o.Type == "boolean" {
		return v == "true" || v == "false"
	}
	return slices.ContainsFunc(o.Values, func(x ConfigValue) bool { return x.Value == v })
}

// toggleIDs are the only on/off options the picker offers: fast mode (Claude
// Code "fast", Codex "fast-mode"). Other toggles are not model settings:
// Claude Code's "ultracode" (category model_config, like fast mode) multiplies
// the cost of a turn, so it is neither shown nor ever set from a choice.
var toggleIDs = map[string]bool{"fast": true, "fast-mode": true}

// offOn finds the off and on values of an on/off option by what they are
// called, never by their position (Claude Code lists "on" first). ok is false
// unless the option has exactly one of each.
func (o ConfigOption) offOn() (off, on string, ok bool) {
	if o.Type == "boolean" {
		return "false", "true", true
	}
	if len(o.Values) != 2 {
		return "", "", false
	}
	for _, v := range o.Values {
		switch strings.ToLower(v.Value) {
		case "off", "false", "disabled":
			off = v.Value
		case "on", "true", "enabled":
			on = v.Value
		}
	}
	return off, on, off != "" && on != "" && off != on
}

// OffOn is offOn for other packages.
func (o ConfigOption) OffOn() (off, on string, ok bool) { return o.offOn() }

// kindOf classifies an option for the picker.
func kindOf(o ConfigOption) string {
	switch {
	case o.Category == "model" || (o.Category == "" && o.ID == "model"):
		return KindModel
	case o.Category == "thought_level" || (o.Category == "thinking" && o.Type == "select"):
		return KindEffort
	case toggleIDs[o.ID]:
		if _, _, ok := o.offOn(); ok {
			return KindToggle
		}
	}
	return ""
}

// fromACP converts what a harness advertises. Options of unknown variants
// are dropped.
// Bounds of what is kept of a harness's report: what is beyond them is
// dropped (ids and values that are too long, since shortening them would
// change them; names and descriptions are shortened).
const (
	maxOptions      = 20
	maxValues       = 500
	maxString       = 200
	maxCatalogModel = 500
)

func clip(s string) string {
	if len(s) <= maxString {
		return s
	}
	return strings.ToValidUTF8(s[:maxString], "")
}

func fromACP(in []acp.SessionConfigOption) []ConfigOption {
	out := []ConfigOption{}
	for _, o := range in {
		if len(out) == maxOptions {
			break
		}
		var c ConfigOption
		switch {
		case o.Select != nil:
			s := o.Select
			c = ConfigOption{ID: string(s.Id), Name: s.Name, Type: "select", Current: string(s.CurrentValue)}
			c.Description = deref(s.Description)
			if s.Category != nil {
				c.Category = string(*s.Category)
			}
			if s.Options.Ungrouped != nil {
				for _, v := range *s.Options.Ungrouped {
					c.Values = append(c.Values, ConfigValue{Value: string(v.Value), Name: v.Name, Description: deref(v.Description)})
				}
			}
			if s.Options.Grouped != nil {
				for _, g := range *s.Options.Grouped {
					for _, v := range g.Options {
						c.Values = append(c.Values, ConfigValue{Value: string(v.Value), Name: v.Name, Description: deref(v.Description), Group: g.Name})
					}
				}
			}
		case o.Boolean != nil:
			b := o.Boolean
			c = ConfigOption{ID: string(b.Id), Name: b.Name, Type: "boolean", Current: fmt.Sprint(b.CurrentValue)}
			c.Description = deref(b.Description)
			if b.Category != nil {
				c.Category = string(*b.Category)
			}
		default:
			continue
		}
		if len(c.ID) > maxString || len(c.Current) > maxString {
			continue
		}
		c.Name, c.Description, c.Category = clip(c.Name), clip(c.Description), clip(c.Category)
		vals := c.Values[:0]
		for _, v := range c.Values {
			if len(vals) == maxValues {
				break
			}
			if len(v.Value) > maxString {
				continue
			}
			v.Name, v.Description, v.Group = clip(v.Name), clip(v.Description), clip(v.Group)
			vals = append(vals, v)
		}
		c.Values = vals
		c.Kind = kindOf(c)
		out = append(out, c)
	}
	return out
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func findOption(opts []ConfigOption, pred func(ConfigOption) bool) (ConfigOption, bool) {
	for _, o := range opts {
		if pred(o) {
			return o, true
		}
	}
	return ConfigOption{}, false
}

// Picker reports whether clients may set the option through a model choice:
// effort and toggles only. Mode, agent and other options are not model
// settings (a session mode can switch the harness's permission handling) and
// are never set from a choice.
func (o ConfigOption) Picker() bool {
	// The id check also covers catalogs stored before toggles were limited to
	// toggleIDs.
	return o.Kind == KindEffort || (o.Kind == KindToggle && toggleIDs[o.ID])
}

func modelOption(opts []ConfigOption) (ConfigOption, bool) {
	return findOption(opts, func(o ConfigOption) bool { return o.Kind == KindModel })
}

// Choice is a model and its options (config option id -> value). An empty
// Model keeps the harness's current model.
type Choice struct {
	Model   string            `json:"model"`
	Options map[string]string `json:"options"`
}

// Empty reports whether the choice selects nothing.
func (c Choice) Empty() bool { return c.Model == "" && len(c.Options) == 0 }

// ParseOptions reads a model_options column.
func ParseOptions(s string) map[string]string {
	m := map[string]string{}
	_ = json.Unmarshal([]byte(s), &m)
	return m
}

// EncodeOptions writes a model_options column.
func EncodeOptions(m map[string]string) string {
	if len(m) == 0 {
		return "{}"
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// AgentChoice is the agent's default choice.
func AgentChoice(a db.Agent) Choice {
	return Choice{Model: a.Model, Options: ParseOptions(a.ModelOptions)}
}

// OwnChoice is the session's own choice (empty: the agent's default).
func OwnChoice(s db.AgentSession) Choice {
	return Choice{Model: s.Model, Options: ParseOptions(s.ModelOptions)}
}

// Catalog is what an agent's harness last reported.
type Catalog struct {
	Harness string    `json:"harness"`
	SeenAt  time.Time `json:"-"`
	// Options is the full set of the last report.
	Options []ConfigOption `json:"options"`
	// ByModel holds the picker options (effort, toggles) last seen while each
	// model was the current one: a harness describes only those of the
	// current model.
	ByModel map[string][]ConfigOption `json:"byModel"`
	// Defaults are the values a fresh session started with (session/new):
	// the harness's own default model and options, which clearing a choice
	// returns to.
	Defaults map[string]string `json:"defaults,omitempty"`
	// Probed is when each model was last tried by the model probe (unix
	// seconds), whatever came of it.
	Probed map[string]int64 `json:"probed,omitempty"`
}

// ModelOption is the catalog's model option, if the harness has one.
func (c Catalog) ModelOption() (ConfigOption, bool) { return modelOption(c.Options) }

// DefaultModelOptions returns the default model and option values from a fresh session.
func (c Catalog) DefaultModelOptions() (string, map[string]string) {
	mo, ok := c.ModelOption()
	if !ok {
		return "", nil
	}
	model := c.Defaults[mo.ID]
	if base, effort, ok := variantParts(model); ok && slices.ContainsFunc(c.ByModel[base], func(o ConfigOption) bool {
		return o.ID == VariantEffortID && o.Has(effort)
	}) {
		defaults := maps.Clone(c.Defaults)
		defaults[VariantEffortID] = effort
		return base, defaults
	}
	return model, c.Defaults
}

// Catalog returns what the agent's harness last reported (ok false: never).
func (m *Manager) Catalog(ctx context.Context, agentID string) (Catalog, bool, error) {
	row, err := m.store.GetModelCatalog(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return Catalog{}, false, nil
	}
	if err != nil {
		return Catalog{}, false, err
	}
	var c Catalog
	if err := json.Unmarshal([]byte(row.Data), &c); err != nil {
		return Catalog{}, false, nil // unreadable: as if never reported
	}
	c.Harness, c.SeenAt = row.Harness, time.Unix(row.SeenAt, 0)
	return c, true, nil
}

// catalogView is what the catalog stores of a report: the options with the
// model option reduced to base models when the harness encodes effort levels
// in model ids, and the effort option of each base model.
func catalogView(opts []ConfigOption) ([]ConfigOption, map[string][]ConfigOption) {
	mo, ok := modelOption(opts)
	if !ok {
		return opts, nil
	}
	s, ok := splitVariants(mo)
	if !ok {
		return opts, nil
	}
	view := slices.Clone(opts)
	extras := map[string][]ConfigOption{}
	for i, o := range view {
		if o.ID == mo.ID && o.Kind == KindModel {
			view[i] = s.view()
		}
	}
	// Every model is described: those without effort levels have no options.
	for _, v := range view[slices.IndexFunc(view, func(o ConfigOption) bool { return o.ID == mo.ID && o.Kind == KindModel })].Values {
		extras[v.Value] = []ConfigOption{}
		if s.efforts[v.Value] != nil {
			extras[v.Value] = []ConfigOption{s.effortOption(v.Value)}
		}
	}
	return view, extras
}

// observeOptions records normalized ConfigOptions (and optional per-model
// option maps reported at initialize by native Codex/Claude drivers).
func (m *Manager) observeOptions(conn *harnessConn, acpID string, opts []ConfigOption, initialByModel map[string][]ConfigOption, fresh bool) {
	m.observeOptionsForce(conn, acpID, opts, initialByModel, fresh, false)
}

func (m *Manager) observeOptionsForce(conn *harnessConn, acpID string, opts []ConfigOption, initialByModel map[string][]ConfigOption, fresh, force bool) {
	conn.mu.Lock()
	if acpID != "" {
		conn.config[acpID] = opts
	}
	if fresh && (conn.defaults == nil || force) && len(opts) > 0 {
		conn.defaults = map[string]string{}
		for _, o := range opts {
			conn.defaults[o.ID] = o.Current
		}
	}
	conn.mu.Unlock()
	// The catalog shows effort levels encoded in model ids as a separate
	// option (see variants.go); the session keeps the harness's own ids.
	view, extras := catalogView(opts)
	m.catMu.Lock()
	defer m.catMu.Unlock()
	ctx := context.WithoutCancel(m.ctx)
	// A pinned thread can teach us its harness's catalog without replacing
	// the agent's primary catalog.
	primary := true
	if ag, err := m.store.GetAgent(ctx, conn.agentID); err == nil {
		primary = ag.Harness == conn.adapter.ID
	}
	var (
		data   string
		seenAt int64
		err    error
	)
	if primary {
		row, readErr := m.store.GetModelCatalog(ctx, conn.agentID)
		err = readErr
		if row.Harness == conn.adapter.ID {
			data, seenAt = row.Data, row.SeenAt
		}
	} else {
		if _, ok := modelOption(view); !ok {
			return
		}
		row, readErr := m.store.GetHarnessModelCatalog(ctx, conn.adapter.ID)
		data, seenAt, err = row.Data, row.SeenAt, readErr
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		m.lg.Warn("read model catalog", "agent", conn.agentID, "err", err)
		return
	}
	var c Catalog
	if data != "" {
		_ = json.Unmarshal([]byte(data), &c)
	}
	if c.ByModel == nil {
		c.ByModel = map[string][]ConfigOption{}
	}
	// A probe session reports a model it was switched to, not the harness's
	// state: only what it says about that model is kept.
	if acpID == "" || !conn.isProbe(acpID) {
		c.Options = view
	}
	if fresh && len(opts) > 0 {
		c.Defaults = map[string]string{}
		for _, o := range opts {
			c.Defaults[o.ID] = o.Current
		}
	}
	for mid, mOpts := range initialByModel {
		if _, known := c.ByModel[mid]; known || len(c.ByModel) < maxCatalogModel {
			c.ByModel[mid] = slices.Clone(mOpts)
		}
	}
	if mo, ok := modelOption(view); ok && mo.Current != "" {
		picker := []ConfigOption{}
		for _, o := range opts {
			if o.Picker() {
				picker = append(picker, o)
			}
		}
		for base, ex := range extras {
			var keep []ConfigOption
			if base == mo.Current {
				keep = picker
			} else {
				for _, o := range c.ByModel[base] {
					if o.ID != VariantEffortID {
						keep = append(keep, o)
					}
				}
			}
			if _, known := c.ByModel[base]; known || len(c.ByModel) < maxCatalogModel {
				c.ByModel[base] = append(slices.Clone(keep), ex...)
			}
		}
		if _, split := extras[mo.Current]; !split {
			if _, known := c.ByModel[mo.Current]; known || len(c.ByModel) < maxCatalogModel {
				c.ByModel[mo.Current] = picker
			}
		}
		// Forget models the harness no longer lists.
		for id := range c.ByModel {
			if !mo.Has(id) && id != mo.Current {
				delete(c.ByModel, id)
			}
		}
		for id := range c.Probed {
			if !mo.Has(id) {
				delete(c.Probed, id)
			}
		}
	}
	b, _ := json.Marshal(c)
	now := time.Now()
	// Unchanged: written again only to refresh "seen at" now and then, unless
	// explicitly forced by a refresh request.
	if !force && data == string(b) && now.Sub(time.Unix(seenAt, 0)) < catalogRefresh {
		return
	}
	if primary {
		if err := m.store.UpsertModelCatalog(ctx, db.UpsertModelCatalogParams{
			AgentID: conn.agentID, Harness: conn.adapter.ID, Data: string(b), SeenAt: now.Unix(),
		}); err != nil {
			m.lg.Warn("store model catalog", "agent", conn.agentID, "err", err)
			return
		}
	}
	// Remembered for the harness as such, for agents that have not run it.
	if len(c.Options) > 0 {
		if err := m.store.UpsertHarnessModelCatalog(ctx, db.UpsertHarnessModelCatalogParams{
			Harness: conn.adapter.ID, Data: string(b), SeenAt: now.Unix(),
		}); err != nil {
			m.lg.Warn("store harness model catalog", "harness", conn.adapter.ID, "err", err)
		}
	}
}

// SharedCatalog is the last catalog any agent's harness reported for the
// harness: a better list than the built-in one for an agent that has not
// run it yet (the account may differ, the harness's own list wins once it
// reports).
func (m *Manager) SharedCatalog(ctx context.Context, harness string) (Catalog, bool) {
	row, err := m.store.GetHarnessModelCatalog(ctx, harness)
	if err != nil {
		return Catalog{}, false
	}
	var c Catalog
	if json.Unmarshal([]byte(row.Data), &c) != nil {
		return Catalog{}, false
	}
	c.Harness, c.SeenAt = harness, time.Unix(row.SeenAt, 0)
	return c, true
}

// catalogRefresh is how stale "seen at" of an unchanged catalog may get.
const catalogRefresh = time.Hour

// RefreshModels asks the agent's harness for its current model catalog, waking
// the agent and starting the harness if needed. For Codex it removes Codex's
// on-disk models cache first so `model/list` fetches fresh models from OpenAI.
func (m *Manager) RefreshModels(ctx context.Context, agentID, harnessID string) error {
	conn, err := m.connectionFor(ctx, agentID, harnessID, nil)
	if err != nil {
		return err
	}
	conn = m.updateForRefresh(ctx, conn)
	if conn.adapter.EffectiveProtocol() == harness.ProtocolCodex && conn.ts != nil {
		_ = conn.ts.Remove(ctx, ".codex/models_cache.json", false)
	}
	return m.refreshConnModels(ctx, conn, true)
}

// updateForRefresh brings the harness to the selected version before its
// models are listed: a running process keeps the version it started with (an
// update only marks it stale), so asking it would list the old models. It
// installs the selected version and, unless a turn uses the process,
// restarts it. On any failure the running process is used as it is.
func (m *Manager) updateForRefresh(ctx context.Context, conn *harnessConn) *harnessConn {
	if m.versions == nil || conn.ts == nil || (conn.adapter.Package == "" && conn.adapter.Binary == "") {
		return conn
	}
	version, err := m.versions.Install(ctx, conn.agentID, conn.adapter, conn.ts, conn.home)
	if err != nil || version == "" || conn.version == "" || version == conn.version {
		return conn
	}
	m.retireOutdated(conn.agentID, conn.adapter.ID, version)
	if c, err := m.connectionFor(ctx, conn.agentID, conn.adapter.ID, nil); err == nil {
		return c
	}
	return conn
}

func (m *Manager) refreshConnModels(ctx context.Context, conn *harnessConn, force bool) error {
	if r, ok := conn.proto.(modelRefresher); ok {
		sctx, cancel := context.WithTimeout(ctx, setOptionTimeout)
		defer cancel()
		opts, byModel, err := r.RefreshModels(sctx)
		if err != nil {
			return err
		}
		if len(opts) > 0 {
			m.observeOptionsForce(conn, "", opts, byModel, true, force)
		}
		return nil
	}
	if !force {
		return nil
	}
	// ACP harnesses report their models in session/new: open a throwaway
	// session to fetch them and close it again when supported.
	sctx, cancel := context.WithTimeout(ctx, setOptionTimeout)
	defer cancel()
	acpID, opts, err := conn.proto.NewSession(sctx, cmp.Or(conn.home, HomeDir), []acp.McpServer{})
	if err != nil {
		return err
	}
	if len(opts) > 0 {
		m.observeOptionsForce(conn, "", opts, nil, true, true)
	}
	if conn.init.AgentCapabilities.SessionCapabilities.Close != nil && !conn.closed() {
		cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), setOptionTimeout)
		defer ccancel()
		_ = conn.proto.CloseSession(cctx, acpID)
	}
	return nil
}

// LiveSwitchable reports whether the agent's running harness switches models
// within its sessions as they are (it reported a model option and did not
// start with a model from the environment). Otherwise a new default model
// needs the harness to restart.
func (m *Manager) LiveSwitchable(agentID string) bool {
	ag, err := m.store.GetAgent(context.WithoutCancel(m.ctx), agentID)
	if err != nil {
		return true
	}
	m.mu.Lock()
	c := m.conns[connKey{agentID: agentID, harness: ag.Harness}]
	m.mu.Unlock()
	if c == nil {
		return true // nothing running: the next start reads the new default
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.startModel != "" {
		return false // its sessions start on the old default
	}
	for _, opts := range c.config {
		if _, ok := modelOption(opts); ok {
			return true
		}
	}
	return false
}

// SetSessionChoice stores a session's model choice; the next turn applies it.
func (m *Manager) SetSessionChoice(ctx context.Context, sessionID string, c Choice) error {
	return m.store.SetSessionModel(ctx, db.SetSessionModelParams{Model: c.Model, ModelOptions: EncodeOptions(c.Options), ID: sessionID})
}

// setOptionTimeout bounds one session/set_config_option request. A harness that
// does not answer it in time keeps serving the turn on its current settings.
var setOptionTimeout = 20 * time.Second

// applyChoice brings the harness session in line with the session's model
// choice (or the agent's default) before a prompt. Only the model and
// options of kind effort and toggle are ever set. What is not chosen returns
// to the harness's defaults (what a fresh session started with), so clearing
// a choice reverts it.
//
// A value the harness refuses, or a request it does not answer within
// setOptionTimeout, leaves the session as it is with a notice, and is not tried
// again on this connection: the turn runs on what the harness reports. Only
// a harness that ended fails the turn.
func (m *Manager) applyChoice(ctx context.Context, conn *harnessConn, sessionID, acpID string, notice func(string)) error {
	sess, err := m.store.GetAgentSession(ctx, sessionID)
	if err != nil {
		return err
	}
	agent, err := m.store.GetAgent(ctx, sess.AgentID)
	if err != nil {
		return err
	}
	want, own := OwnChoice(sess), true
	if want.Empty() {
		// Only inherit the agent's default model when this session runs on the
		// agent's own harness (not a sub-thread pinned to another harness).
		if sess.Harness == "" || sess.Harness == agent.Harness {
			want, own = AgentChoice(agent), false
		}
	}
	current := conn.configFor(acpID)
	mo, hasModel := modelOption(current)
	if !hasModel {
		if own && want.Model != "" && conn.warnOnce(acpID, "nomodels") {
			notice(fmt.Sprintf("%s does not let clients choose a model during a conversation, so this conversation uses the agent's default model.", conn.name))
		}
		return nil
	}
	defaults := conn.defaultValues()
	if defaults == nil {
		if c, ok, _ := m.Catalog(ctx, conn.agentID); ok && c.Harness == conn.adapter.ID {
			defaults = c.Defaults
		}
	}
	targetModel := want.Model
	if sp, ok := splitVariants(mo); ok {
		// The harness encodes effort levels in model ids: the chosen model
		// and effort are one value. Without a chosen model (the harness's
		// default) the effort still applies to the default model.
		base := targetModel
		if base == "" {
			base = sp.baseOf(cmp.Or(defaults[mo.ID], mo.Current))
		}
		effort := want.Options[VariantEffortID]
		if targetModel != "" || effort != "" {
			v, valid := sp.compose(base, effort, defaults[mo.ID], mo.Current)
			if !valid && conn.warnOnce(acpID, "opt:"+VariantEffortID) {
				notice(fmt.Sprintf("Reasoning effort: %q is not available for %s, so this turn uses %q.", effort, valueName(sp.view(), base), valueName(mo, v)))
			}
			targetModel = v
		}
	}
	if targetModel == "" {
		targetModel = defaults[mo.ID] // '' while unknown: keep the current model
	}
	// fatal: the connection or the turn is over.
	fatal := func(err error) bool {
		var se *stoppedError
		return errors.As(err, &se) || conn.ended() || ctx.Err() != nil
	}
	set := func(o ConfigOption, value string) error {
		key := o.ID + "=" + value
		if conn.gaveUpOn(key) {
			return nil
		}
		err := m.setOption(ctx, conn, acpID, o, value)
		if err == nil {
			return nil
		}
		if fatal(err) {
			if conn.ended() {
				return conn.failure()
			}
			return err
		}
		conn.giveUpOn(key)
		what := fmt.Sprintf("the model %q", value)
		if o.Kind != KindModel {
			what = fmt.Sprintf("%s to %q", o.Name, value)
		}
		now := valueName(o, o.Current)
		var de *deadlineError
		if errors.As(err, &de) {
			notice(fmt.Sprintf("%s did not answer switching %s within %s, so this turn uses %s.", conn.name, what, setOptionTimeout, now))
		} else {
			notice(fmt.Sprintf("%s refused to switch %s: %s. This turn uses %s.", conn.name, what, refusal(err), now))
		}
		return nil
	}
	if targetModel != "" && targetModel != mo.Current {
		if err := set(mo, targetModel); err != nil {
			return err
		}
	}
	current = conn.configFor(acpID)
	mo, _ = modelOption(current)
	onDefaultModel := mo.Current == defaults[mo.ID]
	for _, o := range current {
		if !o.Picker() {
			continue // never set from a choice (see Picker)
		}
		v, chosen := want.Options[o.ID]
		switch {
		case chosen && !o.Has(v):
			if conn.warnOnce(acpID, "opt:"+o.ID+"="+v) {
				notice(fmt.Sprintf("%s: %q is not available for %s, so this turn uses %q.", o.Name, v, valueName(mo, mo.Current), valueName(o, o.Current)))
			}
			continue
		case chosen:
		case onDefaultModel && o.Has(defaults[o.ID]):
			v = defaults[o.ID]
		case o.Kind == KindToggle:
			off, _, ok := o.offOn() // by name: Claude Code lists "on" first
			if !ok {
				continue
			}
			v = off
		default:
			continue // another model's effort: as the harness chose it
		}
		if v == o.Current {
			continue
		}
		if err := set(o, v); err != nil {
			return err
		}
	}
	return nil
}

// deadlineError: the harness did not answer within setOptionTimeout.
type deadlineError struct{}

func (deadlineError) Error() string { return "no answer" }

// setOption sends one config option update and records the result.
func (m *Manager) setOption(ctx context.Context, conn *harnessConn, acpID string, o ConfigOption, value string) error {
	sctx, cancel := context.WithTimeout(ctx, setOptionTimeout)
	defer cancel()
	opts, err := conn.proto.SetConfigOption(sctx, acpID, o, value)
	if err != nil {
		if ctx.Err() == nil && errors.Is(sctx.Err(), context.DeadlineExceeded) {
			return &deadlineError{}
		}
		return err
	}
	if opts != nil {
		m.observeOptions(conn, acpID, opts, nil, false)
	} else {
		// No options in the answer: assume the value took (a harness that
		// changes more sends config_option_update).
		conn.setCurrent(acpID, o.ID, value)
	}
	return nil
}

// valueName is the display name of an option value.
func valueName(o ConfigOption, v string) string {
	for _, x := range o.Values {
		if x.Value == v && x.Name != "" {
			return x.Name
		}
	}
	return v
}

// refusalMax bounds a harness's error text in events and notices.
const refusalMax = 2000

// genericMessages are the JSON-RPC errors' standard messages, which say
// nothing about what went wrong.
var genericMessages = map[string]bool{
	"": true, "Internal error": true, "Invalid params": true, "Invalid request": true,
	"Method not found": true, "Parse error": true, "Request cancelled": true,
}

// refusal is the readable part of a harness's error: the more specific of
// the ACP error's message and the text in its data (codex-acp: data.message,
// others: data.error, an {error: {message}} object or a string), without the
// JSON-RPC boilerplate, on one line and at most about refusalMax bytes.
// Without either it is err's own text.
func refusal(err error) string {
	var re *acp.RequestError
	if !errors.As(err, &re) {
		return oneLine(err.Error())
	}
	msg := oneLine(re.Message)
	// claude-agent-acp: "Internal error: API Error: ...".
	if rest, ok := strings.CutPrefix(msg, "Internal error: "); ok && rest != "" {
		msg = rest
	}
	data := oneLine(dataText(re.Data))
	switch {
	case data == "":
	case genericMessages[msg], !strings.Contains(msg, data):
		// The harness's own text, unless the message already holds it
		// with more around it.
		msg = data
	}
	if genericMessages[msg] {
		if s := oneLine(err.Error()); s != "" && (msg == "" || !strings.HasPrefix(s, "{")) {
			msg = s
		}
	}
	return msg
}

// dataText is the message an ACP error's data carries, or "".
func dataText(data any) string {
	switch d := data.(type) {
	case string:
		return d
	case map[string]any:
		for _, k := range []string{"message", "error", "detail"} {
			switch v := d[k].(type) {
			case string:
				if strings.TrimSpace(v) != "" {
					return v
				}
			case map[string]any:
				if s := dataText(v); s != "" {
					return s
				}
			}
		}
	}
	return ""
}

// oneLine collapses s's whitespace and cuts it to about refusalMax bytes.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= refusalMax {
		return s
	}
	cut := refusalMax
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// harnessError is a harness's error answer, shown as its readable message.
type harnessError struct {
	msg string
	err error
}

func (e *harnessError) Error() string { return e.msg }
func (e *harnessError) Unwrap() error { return e.err }
