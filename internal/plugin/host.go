package plugin

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"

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
	GroupMetadata   = "Metadata Enrichers"
)

// PluginConfig holds common and plugin-specific settings under config.json "plugins.<id>".
// Options stores arbitrary plugin-defined JSON keys so future plugins (e.g. ocr) never
// require schema changes to Config.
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
	Handled   bool
	UsedPager bool
	BrowseAct nav.BrowseAction
	PagerRes  pager.Result
	DocMeta   any // optional format handle (e.g. *epub.Book or *pdfview.Document) for ViewerActionPlugins
}

// InspectorPlugin is an optional hook for plugins that own top-level file format
// sniffing, interactive inspection, and non-interactive --cat rendering.
type InspectorPlugin interface {
	Sniff(t Target) bool
	InspectInteractive(tty *term.TTY, t Target, env InspectEnv) (InspectResult, error)
	RenderCat(w io.Writer, t Target, env InspectEnv) (handled bool, err error)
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
	Run           func(tty *term.TTY, cfg config.Config, multiFile bool) (ActionOutcome, error)
	ToggleOverlay imageviewOverlayFn
}

type imageviewOverlayFn = func(base any) (annotated any, badge string, statusMsg string, err error)

// ViewerActionPlugin is an optional hook for plugins that contribute keybindings
// and secondary views (e.g. 'v' visual PDF pages, 'v' EPUB cover art, or 'o' OCR)
// to the pager or image viewers only while enabled.
type ViewerActionPlugin interface {
	ViewerActions(vctx ViewerContext) []ActionSpec
}

// MetaEnricherPlugin is an optional hook for plugins that add properties or tags
// during unified metadata extraction (-m / --json / directory 'i' spot / image 'm').
type MetaEnricherPlugin interface {
	EnrichMeta(path string, head []byte, info *meta.Info)
}

type entry struct {
	plugin  Plugin
	enabled atomic.Bool
	cfg     PluginConfig
}

func (e *entry) info() PluginInfo {
	st := ""
	if sp, ok := e.plugin.(StatusProvider); ok {
		st = sp.Status()
	}
	return PluginInfo{
		ID:             e.plugin.ID(),
		Title:          e.plugin.Title(),
		Group:          e.plugin.Group(),
		Enabled:        e.enabled.Load(),
		DefaultEnabled: e.plugin.DefaultEnabled(),
		Status:         st,
	}
}

// Host manages plugin registration, enable/disable transitions with rollback,
// XDG config validation, and opt-in capability hook dispatch.
type Host struct {
	entries   []*entry
	byID      map[string]*entry
	activeCfg config.Config
}

// NewHost creates a Host populated with plugins in deterministic registration order.
func NewHost(plugins ...Plugin) *Host {
	h := &Host{
		byID: make(map[string]*entry, len(plugins)),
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
	if _, exists := h.byID[id]; exists {
		panic("duplicate plugin ID: " + id)
	}
	e := &entry{plugin: p}
	e.enabled.Store(p.DefaultEnabled())
	h.entries = append(h.entries, e)
	h.byID[id] = e
}

// KnownIDs returns a sorted comma-separated list of registered plugin IDs.
func (h *Host) KnownIDs() string {
	if h == nil || len(h.entries) == 0 {
		return "none"
	}
	ids := make([]string, 0, len(h.entries))
	for _, e := range h.entries {
		ids = append(ids, e.plugin.ID())
	}
	slices.Sort(ids)
	return strings.Join(ids, ", ")
}

// Has reports whether a plugin with id is registered.
func (h *Host) Has(id string) bool {
	if h == nil {
		return false
	}
	_, ok := h.byID[id]
	return ok
}

// IsEnabled reports whether plugin id is currently enabled.
func (h *Host) IsEnabled(id string) bool {
	if h == nil {
		return false
	}
	e, ok := h.byID[id]
	return ok && e.enabled.Load()
}

// PluginConfig returns the loaded PluginConfig block for id, if any.
func (h *Host) PluginConfig(id string) PluginConfig {
	if h == nil {
		return PluginConfig{}
	}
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
	return h.activeCfg
}

// Infos returns immutable snapshots of all registered plugins in registration order.
func (h *Host) Infos() []PluginInfo {
	if h == nil || len(h.entries) == 0 {
		return nil
	}
	out := make([]PluginInfo, 0, len(h.entries))
	for _, e := range h.entries {
		out = append(out, e.info())
	}
	return out
}

// ExportEnvSpec returns a minimal FILELENS_PLUGINS=... assignment reflecting non-default states.
func (h *Host) ExportEnvSpec() string {
	if h == nil {
		return "FILELENS_PLUGINS="
	}
	var parts []string
	for _, e := range h.entries {
		cur := e.enabled.Load()
		if cur != e.plugin.DefaultEnabled() {
			if cur {
				parts = append(parts, e.plugin.ID())
			} else {
				parts = append(parts, "-"+e.plugin.ID())
			}
		}
	}
	return "FILELENS_PLUGINS=" + strings.Join(parts, ",")
}

// ValidateConfigs checks every configured plugin entry against registered plugins
// and invokes each plugin's optional ConfigValidator.
func (h *Host) ValidateConfigs(configs map[string]PluginConfig) error {
	for id, pc := range configs {
		e, ok := h.byID[id]
		if !ok {
			return fmt.Errorf("plugins.%s: unknown plugin (registered: %s)", id, h.KnownIDs())
		}
		if v, ok := e.plugin.(ConfigValidator); ok {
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
	h.activeCfg = cfg

	desired := make(map[string]bool, len(h.entries))
	for _, e := range h.entries {
		id := e.plugin.ID()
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

	// Explicit FILELENS_PLUGINS and --plugins overrides in order.
	for _, t := range cfg.PluginToggles {
		if t.ID == "all" {
			for _, e := range h.entries {
				desired[e.plugin.ID()] = t.Enabled
			}
			continue
		}
		desired[t.ID] = t.Enabled
	}

	type transition struct {
		e    *entry
		prev bool
	}
	var applied []transition
	for _, e := range h.entries {
		want := desired[e.plugin.ID()]
		cur := e.enabled.Load()
		if want == cur {
			if want {
				if err := e.plugin.OnEnable(); err != nil {
					e.enabled.Store(false)
					return fmt.Errorf("enable plugin %q: %w", e.plugin.ID(), err)
				}
			}
			continue
		}
		if want {
			e.enabled.Store(true)
			if err := e.plugin.OnEnable(); err != nil {
				e.enabled.Store(false)
				for i := len(applied) - 1; i >= 0; i-- {
					tr := applied[i]
					if tr.prev {
						tr.e.enabled.Store(true)
						_ = tr.e.plugin.OnEnable()
					} else {
						tr.e.plugin.OnDisable()
						tr.e.enabled.Store(false)
					}
				}
				return fmt.Errorf("enable plugin %q: %w", e.plugin.ID(), err)
			}
		} else {
			e.plugin.OnDisable()
			e.enabled.Store(false)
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
	e, ok := h.byID[id]
	if !ok {
		return PluginInfo{}, fmt.Errorf("unknown plugin %q (registered: %s)", id, h.KnownIDs())
	}
	prev := e.enabled.Load()
	if enabled != prev {
		if enabled {
			e.enabled.Store(true)
			if err := e.plugin.OnEnable(); err != nil {
				e.enabled.Store(false)
				return PluginInfo{}, fmt.Errorf("enable plugin %q: %w", id, err)
			}
		} else {
			e.plugin.OnDisable()
			e.enabled.Store(false)
		}
	}
	if persistPath != "" {
		if err := SavePluginEnabled(persistPath, h, id, enabled); err != nil {
			// Roll back live transition if atomic disk save fails.
			if enabled != prev {
				if prev {
					e.enabled.Store(true)
					_ = e.plugin.OnEnable()
				} else {
					e.plugin.OnDisable()
					e.enabled.Store(false)
				}
			}
			return PluginInfo{}, err
		}
	}
	val := enabled
	e.cfg.Enabled = &val
	return e.info(), nil
}

// Toggle flips plugin id's live state and optionally persists it to persistPath.
func (h *Host) Toggle(id string, persistPath string) (PluginInfo, error) {
	if h == nil {
		return PluginInfo{}, fmt.Errorf("plugin host is not initialized")
	}
	e, ok := h.byID[id]
	if !ok {
		return PluginInfo{}, fmt.Errorf("unknown plugin %q (registered: %s)", id, h.KnownIDs())
	}
	return h.SetEnabled(id, !e.enabled.Load(), persistPath)
}

// InspectInteractive dispatches t to the first enabled matching InspectorPlugin in registration order.
func (h *Host) InspectInteractive(tty *term.TTY, t Target, env InspectEnv) (InspectResult, error) {
	if h == nil {
		return InspectResult{}, nil
	}
	for _, e := range h.entries {
		if !e.enabled.Load() {
			continue
		}
		ip, ok := e.plugin.(InspectorPlugin)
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

// RenderCat dispatches t to the first enabled matching InspectorPlugin for --cat / --lines mode.
func (h *Host) RenderCat(w io.Writer, t Target, env InspectEnv) (bool, error) {
	if h == nil {
		return false, nil
	}
	for _, e := range h.entries {
		if !e.enabled.Load() {
			continue
		}
		ip, ok := e.plugin.(InspectorPlugin)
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
	for _, e := range h.entries {
		if !e.enabled.Load() {
			continue
		}
		tp, ok := e.plugin.(TransformPlugin)
		if !ok || !tp.MatchTransform(filename, language) {
			continue
		}
		fn := tp.Transform
		out = append(out, pager.TransformSpec{
			Key:       tp.ToggleKey(),
			Label:     tp.ToggleLabel(),
			AutoApply: tp.AutoApply(cfg, e.cfg),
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
	for _, e := range h.entries {
		if !e.enabled.Load() {
			continue
		}
		vp, ok := e.plugin.(ViewerActionPlugin)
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
	var enrichers []func(path string, head []byte, info *meta.Info)
	for _, e := range h.entries {
		if !e.enabled.Load() {
			continue
		}
		if mp, ok := e.plugin.(MetaEnricherPlugin); ok {
			enrichers = append(enrichers, mp.EnrichMeta)
		}
	}
	return meta.ExtractOptions{
		IsEnabled: h.IsEnabled,
		Enrichers: enrichers,
	}
}
