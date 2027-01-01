package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/meta"
	"github.com/ramayac/filelens/internal/term"
)

type stubPlugin struct {
	id         string
	title      string
	group      string
	defaultOn  bool
	status     string
	enableErr  error
	validErr   error
	enableCnt  int
	disableCnt int
}

func (p *stubPlugin) ID() string           { return p.id }
func (p *stubPlugin) Title() string        { return p.title }
func (p *stubPlugin) Group() string        { return p.group }
func (p *stubPlugin) DefaultEnabled() bool { return p.defaultOn }
func (p *stubPlugin) Status() string       { return p.status }
func (p *stubPlugin) OnEnable() error {
	if p.enableErr != nil {
		return p.enableErr
	}
	p.enableCnt++
	return nil
}
func (p *stubPlugin) OnDisable() { p.disableCnt++ }
func (p *stubPlugin) ValidateConfig(pc PluginConfig) error {
	if p.validErr != nil {
		return p.validErr
	}
	if pc.Mode == "bad" {
		return errors.New("unsupported mode bad")
	}
	return nil
}
func (p *stubPlugin) EnrichMeta(_ meta.EnrichTarget, info *meta.Info) {
	info.Properties["enriched_by_"+p.id] = "yes"
}

func TestHostRegisterInfosAndDuplicatePanic(t *testing.T) {
	pA := &stubPlugin{id: "alpha", title: "Alpha", group: GroupInspectors, defaultOn: true, status: "ready"}
	pB := &stubPlugin{id: "beta", title: "Beta", group: GroupHelpers, defaultOn: false}
	h := NewHost(pA, pB)

	if !h.Has("alpha") || !h.IsEnabled("alpha") || h.IsEnabled("beta") || h.Has("missing") {
		t.Fatalf("unexpected initial host state: infos=%+v", h.Infos())
	}
	infos := h.Infos()
	if len(infos) != 2 || infos[0].ID != "alpha" || infos[0].Status != "ready" || infos[1].ID != "beta" {
		t.Fatalf("unexpected Infos order/content: %+v", infos)
	}

	defer func() {
		if rec := recover(); rec == nil {
			t.Fatal("expected duplicate plugin ID registration to panic")
		}
	}()
	h.Register(&stubPlugin{id: "alpha", title: "Dup"})
}

func TestHostSyncPrecedenceAndTransactionalRollback(t *testing.T) {
	pA := &stubPlugin{id: "alpha", title: "Alpha", group: GroupInspectors, defaultOn: true}
	pB := &stubPlugin{id: "beta", title: "Beta", group: GroupTransforms, defaultOn: false}
	pC := &stubPlugin{id: "gamma", title: "Gamma", group: GroupHelpers, defaultOn: true}
	h := NewHost(pA, pB, pC)

	// 1. Precedence: DefaultEnabled < config.json < CLI/env PluginToggles
	fFalse := false
	fTrue := true
	fileCfgs := map[string]PluginConfig{
		"alpha": {Enabled: &fFalse, Mode: "manual"},
		"beta":  {Enabled: &fTrue},
	}
	cfg := config.Default()
	cfg.PluginToggles = []config.PluginToggle{
		{ID: "alpha", Enabled: true}, // overrides config.json false -> true
		{ID: "gamma", Enabled: false},
	}
	if err := h.Sync(fileCfgs, cfg); err != nil {
		t.Fatalf("Sync failed: %v", err)
	}
	if !h.IsEnabled("alpha") || !h.IsEnabled("beta") || h.IsEnabled("gamma") {
		t.Fatalf("unexpected states after Sync: %+v", h.Infos())
	}
	if got := h.PluginConfig("alpha").Mode; got != "manual" {
		t.Errorf("expected alpha PluginConfig mode=manual, got %q", got)
	}
	if spec := h.ExportEnvSpec(); spec != "FILELENS_PLUGINS=beta,-gamma" {
		t.Errorf("unexpected ExportEnvSpec: %q", spec)
	}

	// 2. Negative: unknown plugin in toggles or fileConfigs fails closed
	badCfg := config.Default()
	badCfg.PluginToggles = []config.PluginToggle{{ID: "unknown_mod", Enabled: true}}
	if err := h.Sync(nil, badCfg); err == nil || !strings.Contains(err.Error(), "unknown plugin") {
		t.Fatalf("expected unknown plugin error, got %v", err)
	}
	if err := h.Sync(map[string]PluginConfig{"bogus": {}}, config.Default()); err == nil {
		t.Fatal("expected ValidateConfigs error for bogus plugin in config.json")
	}

	// 3. Negative: OnEnable failure rolls back earlier transitions in the same Sync batch
	pGammaFail := &stubPlugin{id: "gamma", title: "Gamma", group: GroupHelpers, defaultOn: false, enableErr: errors.New("missing binary")}
	pFirst := &stubPlugin{id: "first", title: "First", group: GroupInspectors, defaultOn: true}
	h2 := NewHost(pFirst, pGammaFail)

	failCfg := config.Default()
	failCfg.PluginToggles = []config.PluginToggle{
		{ID: "first", Enabled: false}, // applied first
		{ID: "gamma", Enabled: true},  // fails OnEnable -> must roll "first" back to true!
	}
	if err := h2.Sync(nil, failCfg); err == nil || !strings.Contains(err.Error(), "missing binary") {
		t.Fatalf("expected gamma enable error, got %v", err)
	}
	if !h2.IsEnabled("first") || h2.IsEnabled("gamma") {
		t.Fatalf("expected transactional rollback to keep first=true, gamma=false; got %+v", h2.Infos())
	}
}

func TestSaveAndLoadFileConfigsAtomicPreservesUnknownFields(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "filelens", "config.json")

	pA := &stubPlugin{id: "alpha", title: "Alpha", group: GroupInspectors, defaultOn: true}
	pB := &stubPlugin{id: "beta", title: "Beta", group: GroupHelpers, defaultOn: true}
	h := NewHost(pA, pB)

	// ResolveConfigPath checks
	if got := ResolveConfigPath(func(k string) string {
		if k == "FILELENS_CONFIG" {
			return "none"
		}
		return ""
	}); got != "" {
		t.Errorf("expected empty path for FILELENS_CONFIG=none, got %q", got)
	}
	if got := ResolveConfigPath(func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return dir
		}
		return ""
	}); got != cfgPath {
		t.Errorf("expected %q, got %q", cfgPath, got)
	}

	// Missing config.json returns (nil, nil)
	loaded, err := LoadFileConfigs(cfgPath, h)
	if err != nil || loaded != nil {
		t.Fatalf("expected (nil, nil) for missing config.json, got (%v, %v)", loaded, err)
	}

	// Seed config.json with extra top-level and per-plugin fields to verify preservation
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	seed := `{
  "custom_top_key": "keep_me",
  "plugins": {
    "alpha": {
      "enabled": true,
      "mode": "auto",
      "options": { "lang": "eng" }
    }
  }
}
`
	if err := os.WriteFile(cfgPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	// Toggle alpha off and persist atomically
	info, err := h.Toggle("alpha", cfgPath)
	if err != nil || info.Enabled {
		t.Fatalf("Toggle(alpha) failed: info=%+v err=%v", info, err)
	}
	fi, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("expected 0600 permissions on config.json, got %04o", perm)
	}

	rawSaved, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(rawSaved, &root); err != nil {
		t.Fatalf("unmarshal saved config: %v", err)
	}
	if root["custom_top_key"] != "keep_me" {
		t.Errorf("expected custom_top_key preserved, got %+v", root)
	}

	reloaded, err := LoadFileConfigs(cfgPath, h)
	if err != nil {
		t.Fatalf("LoadFileConfigs after save: %v", err)
	}
	if reloaded["alpha"].Enabled == nil || *reloaded["alpha"].Enabled != false || reloaded["alpha"].Mode != "auto" {
		t.Errorf("unexpected reloaded alpha config: %+v", reloaded["alpha"])
	}
	if string(reloaded["alpha"].Options["lang"]) != `"eng"` {
		t.Errorf("expected options.lang preserved, got %s", string(reloaded["alpha"].Options["lang"]))
	}

	// Negative: validator rejection on bad mode in config.json
	badJSON := `{"plugins":{"alpha":{"mode":"bad"}}}`
	if err := os.WriteFile(cfgPath, []byte(badJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFileConfigs(cfgPath, h); err == nil || !strings.Contains(err.Error(), "unsupported mode bad") {
		t.Fatalf("expected validator failure on bad mode, got %v", err)
	}

	// Negative: disk write failure rolls back live SetEnabled state
	// Create a regular file where parent directory is expected so MkdirAll fails deterministically even as root.
	blockerFile := filepath.Join(dir, "not_a_dir")
	if err := os.WriteFile(blockerFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	unwritablePath := filepath.Join(blockerFile, "config.json")
	if !h.IsEnabled("beta") {
		t.Fatal("expected beta initially enabled")
	}
	if _, err := h.SetEnabled("beta", false, unwritablePath); err == nil {
		t.Fatal("expected SetEnabled save error when parent path is a regular file")
	}
	if !h.IsEnabled("beta") {
		t.Fatal("expected live state rollback to keep beta enabled after save failure")
	}
}

func TestRenderDrawerFrameAndListFormatters(t *testing.T) {
	pA := &stubPlugin{id: "epub", title: "EPUB Book Reader", group: GroupInspectors, defaultOn: true}
	pB := &stubPlugin{id: "pdf_visual", title: "PDF Visual Pages", group: GroupHelpers, defaultOn: false, status: "pdftoppm"}
	h := NewHost(pA, pB)

	var tbl bytes.Buffer
	if err := FormatListTable(&tbl, h.Infos(), "/tmp/config.json", true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tbl.String(), "[x] epub") || !strings.Contains(tbl.String(), "[ ] pdf_visual") || !strings.Contains(tbl.String(), "[pdftoppm]") {
		t.Errorf("unexpected table output:\n%s", tbl.String())
	}

	var js bytes.Buffer
	if err := FormatListJSON(&js, h.Infos(), "/tmp/config.json"); err != nil {
		t.Fatal(err)
	}
	var rep ListReport
	if err := json.Unmarshal(js.Bytes(), &rep); err != nil || len(rep.Plugins) != 2 || rep.ConfigPath != "/tmp/config.json" {
		t.Fatalf("unexpected JSON list report: %+v err=%v", rep, err)
	}

	rows, sel := buildDrawerRows(h.Infos())
	var frame bytes.Buffer
	scr := term.NewScreen(&frame)
	cfg := config.Default()
	cfg.NoColor = true
	if err := RenderDrawerFrame(scr, 80, 20, rows, sel, 0, 0, "/tmp/config.json", "", true, cfg); err != nil {
		t.Fatal(err)
	}
	out := frame.String()
	for _, want := range []string{"FileLens Plugins & Mods (1/2 enabled)", "Format Inspectors", "> [x] epub", "Plugins & Mods Help"} {
		if !strings.Contains(out, want) {
			t.Errorf("drawer frame missing %q:\n%s", want, out)
		}
	}

	// Color mode FormatListTable and RenderDrawerFrame
	var colorTbl bytes.Buffer
	if err := FormatListTable(&colorTbl, h.Infos(), "/tmp/config.json", false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(colorTbl.String(), "\x1b[") {
		t.Error("expected ANSI escapes in color FormatListTable")
	}
	var colorFrame bytes.Buffer
	if err := RenderDrawerFrame(term.NewScreen(&colorFrame), 80, 20, rows, sel, 1, 0, "", "custom status", false, config.Default()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(colorFrame.String(), "custom status") {
		t.Error("expected custom status in drawer footer")
	}

	// Verify ConfigHint surfaces active config.json options in drawer footer when statusMsg is empty.
	optRows, optSel := buildDrawerRows([]PluginInfo{{
		ID:         "ocr",
		Title:      "Image & PDF OCR (picgrep)",
		Group:      GroupHelpers,
		Enabled:    true,
		ConfigHint: "config.json: options.min_conf=0.50 (0.0-1.0)",
	}})
	var hintFrame bytes.Buffer
	if err := RenderDrawerFrame(term.NewScreen(&hintFrame), 80, 20, optRows, optSel, 0, 0, "", "", false, cfg); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(hintFrame.String(), "options.min_conf=0.50") {
		t.Errorf("expected ConfigHint in drawer footer, got:\n%s", hintFrame.String())
	}
}

func TestRunDrawerInteractiveKeysAndHooks(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	outFile, err := os.Create(filepath.Join(dir, "tty.out"))
	if err != nil {
		t.Fatal(err)
	}
	defer outFile.Close()

	pA := &stubPlugin{id: "alpha", title: "Alpha", group: GroupInspectors, defaultOn: true}
	pB := &stubPlugin{id: "beta", title: "Beta", group: GroupHelpers, defaultOn: true}
	h := NewHost(pA, pB)
	h.SetConfigPath(cfgPath)

	// Drive RunDrawer: j (move to beta), k (back to alpha), G (end), g (top),
	// ? (open help), Esc (close help), y (copy env OSC 52), Space (toggle alpha off & save), P (close drawer)
	tty := term.NewTestTTY(outFile,
		term.KeyEvent{Kind: term.KeyRune, Rune: 'j'},
		term.KeyEvent{Kind: term.KeyRune, Rune: 'k'},
		term.KeyEvent{Kind: term.KeyRune, Rune: 'G'},
		term.KeyEvent{Kind: term.KeyRune, Rune: 'g'},
		term.KeyEvent{Kind: term.KeyRune, Rune: '?'},
		term.KeyEvent{Kind: term.KeyEsc},
		term.KeyEvent{Kind: term.KeyRune, Rune: 'y'},
		term.KeyEvent{Kind: term.KeyRune, Rune: ' '},
		term.KeyEvent{Kind: term.KeyRune, Rune: 'P'},
	)
	if err := RunDrawer(tty, h, config.Default()); err != nil {
		t.Fatalf("expected err=nil from RunDrawer, got %v", err)
	}
	if h.IsEnabled("alpha") {
		t.Error("expected alpha toggled off via Space in RunDrawer")
	}
	if _, err := os.Stat(cfgPath); err != nil {
		t.Errorf("expected config.json written by RunDrawer: %v", err)
	}

	// Verify MetaExtractOptions skips disabled alpha and runs enabled beta enricher
	opts := h.MetaExtractOptions()
	info := &meta.Info{Properties: make(map[string]string)}
	for _, fn := range opts.Enrichers {
		fn(meta.EnrichTarget{Name: "x.txt"}, info)
	}
	if info.Properties["enriched_by_alpha"] != "" || info.Properties["enriched_by_beta"] != "yes" {
		t.Errorf("unexpected enricher properties: %+v", info.Properties)
	}
}

type fullHookStub struct {
	stubPlugin
}

func (*fullHookStub) Sniff(t Target) bool { return strings.HasSuffix(t.Name, ".custom") }
func (*fullHookStub) InspectInteractive(_ *term.TTY, _ Target, _ InspectEnv) (InspectResult, error) {
	return InspectResult{Handled: true}, nil
}
func (*fullHookStub) RenderCat(w io.Writer, _ Target, _ InspectEnv) (bool, error) {
	_, _ = w.Write([]byte("custom-cat"))
	return true, nil
}
func (*fullHookStub) MatchTransform(name string, _ lang.Language) bool {
	return strings.HasSuffix(name, ".custom")
}
func (*fullHookStub) ToggleKey() rune                                { return 'x' }
func (*fullHookStub) ToggleLabel() string                            { return "custom" }
func (*fullHookStub) AutoApply(_ config.Config, _ PluginConfig) bool { return true }
func (*fullHookStub) Transform(b []byte) ([]byte, error)             { return bytes.ToUpper(b), nil }
func (*fullHookStub) ViewerActions(_ ViewerContext) []ActionSpec {
	return []ActionSpec{{
		Key:      'o',
		Hint:     "o:ocr",
		HelpLine: "o                Run OCR",
		Run: func(*term.TTY, config.Config, bool) (ActionOutcome, error) {
			return ActionOutcome{StatusMsg: "ran"}, nil
		},
	}}
}

type catOverrideStub struct {
	stubPlugin
}

func (*catOverrideStub) RenderCatOverride(w io.Writer, t Target, _ InspectEnv) (bool, error) {
	if !strings.HasSuffix(t.Name, ".custom") {
		return false, nil
	}
	_, _ = w.Write([]byte("override-cat"))
	return true, nil
}

func TestHostDispatchHooksAndAllToggle(t *testing.T) {
	fp := &fullHookStub{stubPlugin: stubPlugin{id: "custom", title: "Custom", group: GroupHelpers, defaultOn: true}}
	co := &catOverrideStub{stubPlugin: stubPlugin{id: "override", title: "Override", group: GroupHelpers, defaultOn: false}}
	h := NewHost(fp, co)

	var catBuf bytes.Buffer
	if ok, err := h.RenderCat(&catBuf, Target{Name: "a.custom"}, InspectEnv{}); !ok || err != nil || catBuf.String() != "custom-cat" {
		t.Fatalf("RenderCat hook failed: ok=%v err=%v out=%q", ok, err, catBuf.String())
	}
	_, _ = h.SetEnabled("override", true, "")
	catBuf.Reset()
	if ok, err := h.RenderCat(&catBuf, Target{Name: "a.custom"}, InspectEnv{}); !ok || err != nil || catBuf.String() != "override-cat" {
		t.Fatalf("CatOverridePlugin hook failed: ok=%v err=%v out=%q", ok, err, catBuf.String())
	}
	if res, err := h.InspectInteractive(nil, Target{Name: "a.custom"}, InspectEnv{}); err != nil || !res.Handled {
		t.Fatalf("InspectInteractive hook failed: %+v %v", res, err)
	}
	if trs := h.TransformsFor("a.custom", lang.Plain{}, config.Default()); len(trs) != 1 || trs[0].Key != 'x' {
		t.Fatalf("TransformsFor hook failed: %+v", trs)
	}
	if acts := h.ViewerActions(ViewerContext{}); len(acts) != 1 || acts[0].Key != 'o' {
		t.Fatalf("ViewerActions hook failed: %+v", acts)
	}

	// Disable all plugins via "all"=false ("none") and verify every hook stops dispatching
	cfg := config.Default()
	cfg.PluginToggles = []config.PluginToggle{{ID: "all", Enabled: false}}
	if err := h.Sync(nil, cfg); err != nil {
		t.Fatal(err)
	}
	if ok, _ := h.RenderCat(&catBuf, Target{Name: "a.custom"}, InspectEnv{}); ok {
		t.Error("expected disabled plugin not to handle RenderCat")
	}
	if res, _ := h.InspectInteractive(nil, Target{Name: "a.custom"}, InspectEnv{}); res.Handled {
		t.Error("expected disabled plugin not to handle InspectInteractive")
	}
	if trs := h.TransformsFor("a.custom", lang.Plain{}, config.Default()); len(trs) != 0 {
		t.Error("expected disabled plugin not to return TransformsFor")
	}
	if acts := h.ViewerActions(ViewerContext{}); len(acts) != 0 {
		t.Error("expected disabled plugin not to return ViewerActions")
	}
}
