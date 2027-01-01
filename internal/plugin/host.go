package plugin

import (
	"encoding/json"
	"fmt"
	"image"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/meta"
	"github.com/ramayac/filelens/internal/nav"
	"github.com/ramayac/filelens/internal/pager"
	"github.com/ramayac/filelens/internal/term"
)

// Canonical plugin group titles displayed in the 'P' Plugins & Mods drawer.
const (
	GroupInspectors = "Format Inspectors"
	GroupTransforms = "Transforms & Views"
	GroupHelpers    = "Media & External Tools"
)

// PluginConfig holds common and plugin-specific settings under config.json "plugins.<id>".
// Options stores arbitrary plugin-defined JSON keys (e.g. plugins.ocr.options.min_conf)
// without requiring schema changes to PluginConfig.
type PluginConfig struct {
	Enabled *bool                      `json:"enabled,omitempty"`
	Mode    string                     `json:"mode,omitempty"`
	Options map[string]json.RawMessage `json:"options,omitempty"`
}

// PluginInfo is the immutable snapshot descriptor of a registered plugin,
// rendered by --list-plugins and the interactive 'P' Plugins drawer.
type PluginInfo struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Group          string `json:"group"`
	Enabled        bool   `json:"enabled"`
	DefaultEnabled bool   `json:"default_enabled"`
	Status         string `json:"status,omitempty"`
	ConfigHint     string `json:"config_hint,omitempty"`
}

// Plugin is the minimal contract implemented by every FileLens plugin.
// Additional capabilities are discovered through narrow opt-in hook interfaces.
type Plugin interface {
	ID() string
	Title() string
	Group() string
	DefaultEnabled() bool
	OnEnable() error
	OnDisable()
}

// ConfigValidator is an optional hook allowing a plugin to validate its
// PluginConfig block when loading or saving config.json.
type ConfigValidator interface {
	ValidateConfig(cfg PluginConfig) error
}

// StatusProvider is an optional hook allowing a plugin (such as external helper
// integrations like pdf_visual or ocr) to report live availability in the drawer.
type StatusProvider interface {
	Status() string
}

// ConfigHintProvider is an optional hook allowing a plugin to surface its tunable
// config.json options or active settings in the 'P' Plugins drawer and --list-plugins.
type ConfigHintProvider interface {
	ConfigHint(pcfg PluginConfig) string
}

// Target describes a file on disk or an in-memory payload (e.g. archive entry or stdin)
// evaluated by InspectorPlugins.
type Target struct {
	Name     string
	DiskPath string
	Head     []byte
	Data     []byte
	Size     int64
	Regular  bool
	ReaderAt io.ReaderAt
}

// InspectEnv supplies runtime context to InspectorPlugins for interactive and --cat modes.
type InspectEnv struct {
	Cfg           config.Config
	Reg           *lang.Registry
	Host          *Host
	MultiFile     bool
	CanBack       bool
	CanForward    bool
	StartLine     int
	Anchor        string
	SiblingBadge  string
	FileBadge     string
	InitialStatus string
	ViewNested    func(tty *term.TTY, name string, data []byte) error
}

// InspectResult carries the exit outcome of an interactive InspectorPlugin.
type InspectResult struct {
	Handled     bool
	UsedPager   bool
	BrowseAct   nav.BrowseAction
	PagerRes    pager.Result
	DocMeta     any          // optional format handle (e.g. *epub.Book or *pdfview.Document)
	ActionSpecs []ActionSpec // ViewerActions resolved for the pager session
}

// InspectorPlugin is an optional hook for plugins that own top-level file format
// sniffing, interactive inspection, and non-interactive --cat rendering.
type InspectorPlugin interface {
	Sniff(t Target) bool
	InspectInteractive(tty *term.TTY, t Target, env InspectEnv) (InspectResult, error)
	RenderCat(w io.Writer, t Target, env InspectEnv) (handled bool, err error)
}

// CatOverridePlugin is an optional hook for helper plugins (such as ocr) that
// override --cat / --lines output for matching targets when requested by config/flags.
type CatOverridePlugin interface {
	RenderCatOverride(w io.Writer, t Target, env InspectEnv) (handled bool, err error)
}

// TransformPlugin is an optional hook for plugins that contribute key-toggled
// (and optionally auto-applied) buffer view transformations in the pager.
type TransformPlugin interface {
	MatchTransform(filename string, language lang.Language) bool
	ToggleKey() rune
	ToggleLabel() string
	AutoApply(cfg config.Config, pcfg PluginConfig) bool
	Transform(src []byte) ([]byte, error)
}

// ViewerKind identifies which interactive viewer surface is active.
type ViewerKind uint8

const (
	ViewerPager ViewerKind = iota
	ViewerImage
	ViewerPDFVisual
)

// ViewerContext describes the currently displayed view for ViewerActionPlugins.
type ViewerContext struct {
	Kind       ViewerKind
	Name       string
	DiskPath   string
	Language   lang.Language
	Data       []byte
	Meta       any
	PageGetter func() int // optional 1-based current page accessor for multi-page visual viewers
	Host       *Host
	Reg        *lang.Registry
}

// ActionOutcome describes what happened after a ViewerActionPlugin shortcut ran.
type ActionOutcome struct {
	BrowseAct  nav.BrowseAction
	ExitViewer bool
	StatusMsg  string
}

// ActionSpec binds a single key shortcut contributed by an enabled ViewerActionPlugin.
// Either Run (action/sub-view) or ToggleOverlay (in-place image overlay such as OCR boxes) is set.
type ActionSpec struct {
	Key           rune
	Hint          string
	HelpLine      string
	BusyMsg       string
	Run           func(tty *term.TTY, cfg config.Config, multiFile bool) (ActionOutcome, error)
	ToggleOverlay func(base image.Image) (annotated image.Image, badge string, statusMsg string, err error)
}

// ViewerActionPlugin is an optional hook for plugins that contribute keybindings
// and secondary views (e.g. 'v' visual PDF pages, 'v' EPUB cover art, or 'o' OCR)
// to the pager or image viewers only while enabled.
type ViewerActionPlugin interface {
	ViewerActions(vctx ViewerContext) []ActionSpec
}

// MetaEnricherPlugin is an optional hook for plugins that add properties or tags
// during unified metadata extraction (-m / --json / directory 'i' spot / image 'm').
type MetaEnricherPlugin interface {
	EnrichMeta(t meta.EnrichTarget, info *meta.Info)
}

type entry struct {
	plugin  Plugin
	enabled bool
	cfg     PluginConfig
}

type entrySnapshot struct {
	plugin  Plugin
	enabled bool
	cfg     PluginConfig
}

// Host manages plugin registration, enable/disable transitions with rollback,
// XDG config validation, and opt-in capability hook dispatch.
type Host struct {
	mu        sync.RWMutex
	entries   []*entry
	byID      map[string]*entry
	activeCfg config.Config
	cfgPath   string
}

// NewHost creates a Host populated with plugins in deterministic registration order.
func NewHost(plugins ...Plugin) *Host {
	h := &Host{
		byID:      make(map[string]*entry, len(plugins)),
		activeCfg: config.Default(),
	}
	for _, p := range plugins {
		h.Register(p)
	}
	return h
}

// Register adds p to the host in registration order, panicking on duplicate IDs.
func (h *Host) Register(p Plugin) {
	if p == nil {
		return
	}
	id := p.ID()
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.byID[id]; exists {
		panic("duplicate plugin ID: " + id)
	}
	e := &entry{plugin: p, enabled: p.DefaultEnabled()}
	h.entries = append(h.entries, e)
	h.byID[id] = e
}

func (h *Host) snapshots() []entrySnapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]entrySnapshot, len(h.entries))
	for i, e := range h.entries {
		out[i] = entrySnapshot{
			plugin:  e.plugin,
			enabled: e.enabled,
			cfg:     e.cfg,
		}
	}
	return out
}

func formatPluginConfigSummary(pcfg PluginConfig) string {
	var parts []string
	if m := strings.TrimSpace(pcfg.Mode); m != "" {
		parts = append(parts, "mode="+m)
	}
	if len(pcfg.Options) > 0 {
		keys := make([]string, 0, len(pcfg.Options))
		for k := range pcfg.Options {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			parts = append(parts, k+"="+strings.TrimSpace(string(pcfg.Options[k])))
		}
	}
	return strings.Join(parts, ", ")
}

func snapshotInfo(p Plugin, enabled bool, pcfg PluginConfig) PluginInfo {
	st := ""
	if sp, ok := p.(StatusProvider); ok {
		st = sp.Status()
	}
	hint := ""
	if hp, ok := p.(ConfigHintProvider); ok {
		hint = hp.ConfigHint(pcfg)
	} else {
		hint = formatPluginConfigSummary(pcfg)
	}
	return PluginInfo{
		ID:             p.ID(),
		Title:          p.Title(),
		Group:          p.Group(),
		Enabled:        enabled,
		DefaultEnabled: p.DefaultEnabled(),
		Status:         st,
		ConfigHint:     hint,
	}
}

// KnownIDs returns a sorted comma-separated list of registered plugin IDs.
func (h *Host) KnownIDs() string {
	if h == nil {
		return "none"
	}
	h.mu.RLock()
	if len(h.entries) == 0 {
		h.mu.RUnlock()
		return "none"
	}
	ids := make([]string, 0, len(h.entries))
	for _, e := range h.entries {
		ids = append(ids, e.plugin.ID())
	}
	h.mu.RUnlock()
	slices.Sort(ids)
	return strings.Join(ids, ", ")
}

// Has reports whether a plugin with id is registered.
func (h *Host) Has(id string) bool {
	if h == nil {
		return false
	}
	h.mu.RLock()
	_, ok := h.byID[id]
	h.mu.RUnlock()
	return ok
}

// IsEnabled reports whether plugin id is currently enabled.
func (h *Host) IsEnabled(id string) bool {
	if h == nil {
		return false
	}
	h.mu.RLock()
	e, ok := h.byID[id]
	enabled := ok && e.enabled
	h.mu.RUnlock()
	return enabled
}

// PluginConfig returns the loaded PluginConfig block for id, if any.
func (h *Host) PluginConfig(id string) PluginConfig {
	if h == nil {
		return PluginConfig{}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if e, ok := h.byID[id]; ok {
		return e.cfg
	}
	return PluginConfig{}
}

// Config returns the active CLI/env Config last synchronized into Host.
func (h *Host) Config() config.Config {
	if h == nil {
		return config.Default()
	}
	h.mu.RLock()
	cfg := h.activeCfg
	h.mu.RUnlock()
	return cfg
}

// SetConfig updates the active CLI/env Config stored on Host.
func (h *Host) SetConfig(cfg config.Config) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.activeCfg = cfg
	h.mu.Unlock()
}

// ConfigPath returns the XDG config.json persistence path associated with Host.
func (h *Host) ConfigPath() string {
	if h == nil {
		return ""
	}
	h.mu.RLock()
	p := h.cfgPath
	h.mu.RUnlock()
	return p
}

// SetConfigPath associates an XDG config.json persistence path with Host.
func (h *Host) SetConfigPath(path string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.cfgPath = path
	h.mu.Unlock()
}

// Infos returns immutable snapshots of all registered plugins in registration order.
func (h *Host) Infos() []PluginInfo {
	if h == nil {
		return nil
	}
	snaps := h.snapshots()
	if len(snaps) == 0 {
		return nil
	}
	out := make([]PluginInfo, 0, len(snaps))
	for _, s := range snaps {
		out = append(out, snapshotInfo(s.plugin, s.enabled, s.cfg))
	}
	return out
}

// ExportEnvSpec returns a minimal FILELENS_PLUGINS=... assignment reflecting non-default states.
func (h *Host) ExportEnvSpec() string {
	if h == nil {
		return "FILELENS_PLUGINS="
	}
	snaps := h.snapshots()
	var parts []string
	for _, s := range snaps {
		if s.enabled != s.plugin.DefaultEnabled() {
			if s.enabled {
				parts = append(parts, s.plugin.ID())
			} else {
				parts = append(parts, "-"+s.plugin.ID())
			}
		}
	}
	return "FILELENS_PLUGINS=" + strings.Join(parts, ",")
}

// ValidateConfigs checks every configured plugin entry against registered plugins
// and invokes each plugin's optional ConfigValidator.
func (h *Host) ValidateConfigs(configs map[string]PluginConfig) error {
	for id, pc := range configs {
		h.mu.RLock()
		e, ok := h.byID[id]
		var p Plugin
		if ok {
			p = e.plugin
		}
		h.mu.RUnlock()
		if !ok {
			return fmt.Errorf("plugins.%s: unknown plugin (registered: %s)", id, h.KnownIDs())
		}
		if v, ok := p.(ConfigValidator); ok {
			if err := v.ValidateConfig(pc); err != nil {
				return fmt.Errorf("plugins.%s: %w", id, err)
			}
		}
	}
	return nil
}

// ResolveToggles validates CLI/env PluginToggles against registered plugin IDs.
func (h *Host) ResolveToggles(toggles []config.PluginToggle) error {
	for _, t := range toggles {
		if t.ID == "all" {
			continue
		}
		if !h.Has(t.ID) {
			return fmt.Errorf("unknown plugin %q (registered: %s)", t.ID, h.KnownIDs())
		}
	}
	return nil
}

// Sync reconciles every registered plugin's live state with precedence:
// DefaultEnabled() < fileConfigs (config.json) < legacy flags < FILELENS_PLUGINS / --plugins.
// Rolls back already-applied transitions if any newly enabled plugin fails OnEnable().
func (h *Host) Sync(fileConfigs map[string]PluginConfig, cfg config.Config) error {
	if h == nil {
		return nil
	}
	if err := h.ValidateConfigs(fileConfigs); err != nil {
		return err
	}
	if err := h.ResolveToggles(cfg.PluginToggles); err != nil {
		return err
	}

	h.mu.Lock()
	h.activeCfg = cfg
	entries := slices.Clone(h.entries)
	desired := make(map[string]bool, len(entries))
	curStates := make(map[string]bool, len(entries))
	for _, e := range entries {
		id := e.plugin.ID()
		curStates[id] = e.enabled
		want := e.plugin.DefaultEnabled()
		if fc, ok := fileConfigs[id]; ok {
			e.cfg = fc
			if fc.Enabled != nil {
				want = *fc.Enabled
			}
		} else {
			e.cfg = PluginConfig{}
		}
		desired[id] = want
	}
	for _, t := range cfg.PluginToggles {
		if t.ID == "all" {
			for _, e := range entries {
				desired[e.plugin.ID()] = t.Enabled
			}
			continue
		}
		desired[t.ID] = t.Enabled
	}
	h.mu.Unlock()

	setEntryEnabled := func(e *entry, val bool) {
		h.mu.Lock()
		e.enabled = val
		h.mu.Unlock()
	}

	type transition struct {
		e    *entry
		prev bool
	}
	var applied []transition
	for _, e := range entries {
		id := e.plugin.ID()
		want := desired[id]
		cur := curStates[id]
		if want == cur {
			if want {
				if err := e.plugin.OnEnable(); err != nil {
					setEntryEnabled(e, false)
					return fmt.Errorf("enable plugin %q: %w", id, err)
				}
			}
			continue
		}
		if want {
			setEntryEnabled(e, true)
			if err := e.plugin.OnEnable(); err != nil {
				setEntryEnabled(e, false)
				for i := len(applied) - 1; i >= 0; i-- {
					tr := applied[i]
					if tr.prev {
						setEntryEnabled(tr.e, true)
						_ = tr.e.plugin.OnEnable()
					} else {
						tr.e.plugin.OnDisable()
						setEntryEnabled(tr.e, false)
					}
				}
				return fmt.Errorf("enable plugin %q: %w", id, err)
			}
		} else {
			e.plugin.OnDisable()
			setEntryEnabled(e, false)
		}
		applied = append(applied, transition{e: e, prev: cur})
	}
	return nil
}

// SetEnabled sets plugin id's live state transactionally and, when persistPath != "",
// atomically persists plugins.<id>.enabled to config.json (rolling back on save error).
func (h *Host) SetEnabled(id string, enabled bool, persistPath string) (PluginInfo, error) {
	if h == nil {
		return PluginInfo{}, fmt.Errorf("plugin host is not initialized")
	}
	h.mu.RLock()
	e, ok := h.byID[id]
	var prev bool
	if ok {
		prev = e.enabled
	}
	h.mu.RUnlock()
	if !ok {
		return PluginInfo{}, fmt.Errorf("unknown plugin %q (registered: %s)", id, h.KnownIDs())
	}

	setEntryEnabled := func(val bool) {
		h.mu.Lock()
		e.enabled = val
		h.mu.Unlock()
	}

	if enabled != prev {
		if enabled {
			setEntryEnabled(true)
			if err := e.plugin.OnEnable(); err != nil {
				setEntryEnabled(false)
				return PluginInfo{}, fmt.Errorf("enable plugin %q: %w", id, err)
			}
		} else {
			e.plugin.OnDisable()
			setEntryEnabled(false)
		}
	}
	if persistPath != "" {
		if err := SavePluginEnabled(persistPath, h, id, enabled); err != nil {
			// Roll back live transition if atomic disk save fails.
			if enabled != prev {
				if prev {
					setEntryEnabled(true)
					_ = e.plugin.OnEnable()
				} else {
					e.plugin.OnDisable()
					setEntryEnabled(false)
				}
			}
			return PluginInfo{}, err
		}
	}
	val := enabled
	h.mu.Lock()
	e.cfg.Enabled = &val
	pcfg := e.cfg
	h.mu.Unlock()
	return snapshotInfo(e.plugin, enabled, pcfg), nil
}

// Toggle flips plugin id's live state and optionally persists it to persistPath.
func (h *Host) Toggle(id string, persistPath string) (PluginInfo, error) {
	if h == nil {
		return PluginInfo{}, fmt.Errorf("plugin host is not initialized")
	}
	h.mu.RLock()
	e, ok := h.byID[id]
	var cur bool
	if ok {
		cur = e.enabled
	}
	h.mu.RUnlock()
	if !ok {
		return PluginInfo{}, fmt.Errorf("unknown plugin %q (registered: %s)", id, h.KnownIDs())
	}
	return h.SetEnabled(id, !cur, persistPath)
}

// InspectInteractive dispatches t to the first enabled matching InspectorPlugin in registration order.
func (h *Host) InspectInteractive(tty *term.TTY, t Target, env InspectEnv) (InspectResult, error) {
	if h == nil {
		return InspectResult{}, nil
	}
	for _, s := range h.snapshots() {
		if !s.enabled {
			continue
		}
		ip, ok := s.plugin.(InspectorPlugin)
		if !ok || !ip.Sniff(t) {
			continue
		}
		res, err := ip.InspectInteractive(tty, t, env)
		if err != nil {
			return InspectResult{}, err
		}
		if res.Handled {
			return res, nil
		}
	}
	return InspectResult{}, nil
}

// RenderCat dispatches t to enabled CatOverridePlugins first, then to the first enabled
// matching InspectorPlugin in registration order for --cat / --lines mode.
func (h *Host) RenderCat(w io.Writer, t Target, env InspectEnv) (bool, error) {
	if h == nil {
		return false, nil
	}
	snaps := h.snapshots()
	for _, s := range snaps {
		if !s.enabled {
			continue
		}
		co, ok := s.plugin.(CatOverridePlugin)
		if !ok {
			continue
		}
		handled, err := co.RenderCatOverride(w, t, env)
		if err != nil {
			return true, err
		}
		if handled {
			return true, nil
		}
	}
	for _, s := range snaps {
		if !s.enabled {
			continue
		}
		ip, ok := s.plugin.(InspectorPlugin)
		if !ok || !ip.Sniff(t) {
			continue
		}
		handled, err := ip.RenderCat(w, t, env)
		if err != nil {
			return true, err
		}
		if handled {
			return true, nil
		}
	}
	return false, nil
}

// TransformsFor returns active pager buffer transforms contributed by enabled TransformPlugins.
func (h *Host) TransformsFor(filename string, language lang.Language, cfg config.Config) []pager.TransformSpec {
	if h == nil {
		return nil
	}
	var out []pager.TransformSpec
	for _, s := range h.snapshots() {
		if !s.enabled {
			continue
		}
		tp, ok := s.plugin.(TransformPlugin)
		if !ok || !tp.MatchTransform(filename, language) {
			continue
		}
		fn := tp.Transform
		out = append(out, pager.TransformSpec{
			Key:       tp.ToggleKey(),
			Label:     tp.ToggleLabel(),
			AutoApply: tp.AutoApply(cfg, s.cfg),
			Transform: fn,
		})
	}
	return out
}

// ViewerActions collects active key shortcuts for vctx from all enabled ViewerActionPlugins.
func (h *Host) ViewerActions(vctx ViewerContext) []ActionSpec {
	if h == nil {
		return nil
	}
	var out []ActionSpec
	for _, s := range h.snapshots() {
		if !s.enabled {
			continue
		}
		vp, ok := s.plugin.(ViewerActionPlugin)
		if !ok {
			continue
		}
		for _, act := range vp.ViewerActions(vctx) {
			if act.Key != 0 && (act.Run != nil || act.ToggleOverlay != nil) {
				out = append(out, act)
			}
		}
	}
	return out
}

// MetaExtractOptions builds meta.ExtractOptions reflecting enabled plugins and MetaEnricherPlugins.
func (h *Host) MetaExtractOptions() meta.ExtractOptions {
	if h == nil {
		return meta.ExtractOptions{}
	}
	var enrichers []func(t meta.EnrichTarget, info *meta.Info)
	for _, s := range h.snapshots() {
		if !s.enabled {
			continue
		}
		if mp, ok := s.plugin.(MetaEnricherPlugin); ok {
			enrichers = append(enrichers, mp.EnrichMeta)
		}
	}
	return meta.ExtractOptions{
		IsEnabled: h.IsEnabled,
		Enrichers: enrichers,
	}
}
