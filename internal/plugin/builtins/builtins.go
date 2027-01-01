package builtins

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ramayac/filelens/internal/archive"
	"github.com/ramayac/filelens/internal/audio"
	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/epub"
	"github.com/ramayac/filelens/internal/guard"
	"github.com/ramayac/filelens/internal/heic"
	imageview "github.com/ramayac/filelens/internal/image"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/lang/csv"
	"github.com/ramayac/filelens/internal/lang/env"
	jsonlang "github.com/ramayac/filelens/internal/lang/json"
	"github.com/ramayac/filelens/internal/lang/markdown"
	"github.com/ramayac/filelens/internal/lang/nfo"
	"github.com/ramayac/filelens/internal/meta"
	"github.com/ramayac/filelens/internal/nav"
	"github.com/ramayac/filelens/internal/pager"
	pdfview "github.com/ramayac/filelens/internal/pdf"
	"github.com/ramayac/filelens/internal/plugin"
	"github.com/ramayac/filelens/internal/term"
	"github.com/ramayac/filelens/internal/torrent"
)

// NewDefaultHost returns a plugin.Host populated with all built-in FileLens plugins
// in deterministic priority order (EPUB before generic ZIP archive).
func NewDefaultHost() *plugin.Host {
	ocrMod := newOCRPlugin()
	h := plugin.NewHost(
		// Format Inspectors
		&epubInspector{},
		&archiveInspector{},
		&audioInspector{},
		&imageInspector{},
		&pdfInspector{},
		&torrentInspector{},

		// Transforms & Views
		newLangTransform("csv_table", "CSV/TSV Unicode Tables (t)", csv.New(), func(cfg config.Config, pcfg plugin.PluginConfig) bool {
			if cfg.CSVTableSet {
				return cfg.CSVTable
			}
			return !strings.EqualFold(pcfg.Mode, "manual")
		}),
		newLangTransform("json_pretty", "JSON Pretty-Print (p)", jsonlang.New(), func(_ config.Config, pcfg plugin.PluginConfig) bool {
			return strings.EqualFold(pcfg.Mode, "auto")
		}),
		newLangTransform("secret_mask", "Env Secret Masking (S)", env.New(), func(cfg config.Config, pcfg plugin.PluginConfig) bool {
			if cfg.MaskSecretsSet {
				return cfg.MaskSecrets
			}
			return cfg.MaskSecrets || strings.EqualFold(pcfg.Mode, "auto")
		}),
		newLangTransform("mermaid", "Markdown Mermaid Diagrams (v)", markdown.New(), func(_ config.Config, pcfg plugin.PluginConfig) bool {
			return strings.EqualFold(pcfg.Mode, "auto")
		}),
		newLangTransform("cp437", "NFO DOS CP437 Art (c)", nfo.New(), func(_ config.Config, pcfg plugin.PluginConfig) bool {
			return strings.EqualFold(pcfg.Mode, "auto")
		}),

		// Media & External Tools
		&epubCoverPlugin{},
		&pdfVisualPlugin{},
		&exifMetaPlugin{},
		ocrMod,
	)
	ocrMod.host = h
	return h
}

type basePlugin struct {
	id        string
	title     string
	group     string
	defaultOn bool
}

func (b basePlugin) ID() string           { return b.id }
func (b basePlugin) Title() string        { return b.title }
func (b basePlugin) Group() string        { return b.group }
func (b basePlugin) DefaultEnabled() bool { return b.defaultOn }
func (b basePlugin) OnEnable() error      { return nil }
func (b basePlugin) OnDisable()           {}

// EmitBuffer renders buf in --cat or --lines pane mode using active TransformPlugins from host.
func EmitBuffer(w io.Writer, buf *buffer.Buffer, language lang.Language, cfg config.Config, host *plugin.Host) error {
	if host != nil {
		specs := host.TransformsFor(buf.Name(), language, cfg)
		buf, _ = pager.ApplyTransformSpecs(buf, specs)
	} else {
		buf, _ = pager.ApplyAutoTransform(buf, language, cfg)
	}
	if cfg.Pane.Enabled {
		return pager.RenderRange(w, buf, language, cfg, cfg.Pane.Start, cfg.Pane.End)
	}
	return pager.RenderCat(w, buf, language, cfg)
}

// RunPager opens buf in the interactive pager with all enabled TransformPlugins and ViewerActionPlugins.
func RunPager(tty *term.TTY, buf *buffer.Buffer, language lang.Language, diskPath string, docMeta any, env plugin.InspectEnv) (pager.Result, []plugin.ActionSpec, error) {
	var transforms []pager.TransformSpec
	var actionSpecs []plugin.ActionSpec
	var extraActions []pager.ExtraAction
	if env.Host != nil {
		transforms = env.Host.TransformsFor(buf.Name(), language, env.Cfg)
		actionSpecs = env.Host.ViewerActions(plugin.ViewerContext{
			Kind:     plugin.ViewerPager,
			Name:     buf.Name(),
			DiskPath: diskPath,
			Language: language,
			Meta:     docMeta,
			Host:     env.Host,
			Reg:      env.Reg,
		})
		for _, as := range actionSpecs {
			extraActions = append(extraActions, pager.ExtraAction{
				Key:      as.Key,
				Hint:     as.Hint,
				HelpLine: as.HelpLine,
			})
		}
	}
	startLine := env.StartLine
	if env.Anchor != "" {
		startLine = nav.FindHeadingLine(buf, env.Anchor)
	}
	p := pager.New(buf, language, env.Cfg, pager.Options{
		StartLine:            startLine,
		CanBack:              env.CanBack,
		CanForward:           env.CanForward,
		MultiFile:            env.MultiFile,
		TransformsConfigured: env.Host != nil,
		Transforms:           transforms,
		ExtraActions:         extraActions,
		SiblingBadge:         env.SiblingBadge,
		FileBadge:            env.FileBadge,
		InitialStatus:        env.InitialStatus,
	})
	res, err := p.Run(tty)
	return res, actionSpecs, err
}

func buildViewerExtraKeys(host *plugin.Host, vctx plugin.ViewerContext, cfg config.Config, multiFile bool) []imageview.ExtraKey {
	if host == nil {
		return nil
	}
	specs := host.ViewerActions(vctx)
	if len(specs) == 0 {
		return nil
	}
	out := make([]imageview.ExtraKey, 0, len(specs))
	for _, sp := range specs {
		runFn := sp.Run
		ek := imageview.ExtraKey{
			Key:           sp.Key,
			Hint:          sp.Hint,
			HelpLine:      sp.HelpLine,
			BusyMsg:       sp.BusyMsg,
			ToggleOverlay: sp.ToggleOverlay,
		}
		if runFn != nil {
			ek.OnPress = func(tty *term.TTY) (nav.BrowseAction, bool, string, error) {
				oc, err := runFn(tty, cfg, multiFile)
				return oc.BrowseAct, oc.ExitViewer, oc.StatusMsg, err
			}
		}
		out = append(out, ek)
	}
	return out
}

func extractMeta(path string, raw []byte, reg *lang.Registry, host *plugin.Host) (*meta.Info, error) {
	var opts meta.ExtractOptions
	if host != nil {
		opts = host.MetaExtractOptions()
	}
	return meta.ExtractWithOptions(path, raw, reg, opts)
}

func renderMetaCat(w io.Writer, t plugin.Target, env plugin.InspectEnv) (bool, error) {
	info, err := extractMeta(t.Name, t.Data, env.Reg, env.Host)
	if err != nil {
		return false, nil
	}
	return true, meta.FormatTable(w, info, env.Cfg.NoColor)
}

// ExtractMetaLines formats unified metadata summary lines honoring enabled plugins and enrichers.
func ExtractMetaLines(path string, raw []byte, reg *lang.Registry, host *plugin.Host) []string {
	if mi, err := extractMeta(path, raw, reg, host); err == nil {
		return meta.FormatLines(mi)
	}
	return nil
}

func openTargetReaderAt(t plugin.Target) (io.ReaderAt, int64, func(), error) {
	if t.ReaderAt != nil {
		return t.ReaderAt, t.Size, func() {}, nil
	}
	if t.Data != nil {
		return bytes.NewReader(t.Data), int64(len(t.Data)), func() {}, nil
	}
	if t.DiskPath != "" && t.Regular {
		f, err := os.Open(t.DiskPath)
		if err != nil {
			return nil, 0, nil, err
		}
		sz := t.Size
		if sz <= 0 {
			if fi, serr := f.Stat(); serr == nil {
				sz = fi.Size()
			}
		}
		return f, sz, func() { _ = f.Close() }, nil
	}
	raw, _, _, err := buffer.ReadFileBounded(t.DiskPath, buffer.MaxNonRegularBytes)
	if err != nil {
		return nil, 0, nil, err
	}
	return bytes.NewReader(raw), int64(len(raw)), func() {}, nil
}

// ---------------------------------------------------------------------------
// 1. Format Inspectors
// ---------------------------------------------------------------------------

type epubInspector struct{}

func (*epubInspector) ID() string           { return "epub" }
func (*epubInspector) Title() string        { return "EPUB Book Reader" }
func (*epubInspector) Group() string        { return plugin.GroupInspectors }
func (*epubInspector) DefaultEnabled() bool { return true }
func (*epubInspector) OnEnable() error      { return nil }
func (*epubInspector) OnDisable()           {}

func (*epubInspector) Sniff(t plugin.Target) bool {
	return epub.Sniff(t.Name, t.Head)
}

func (p *epubInspector) parse(t plugin.Target, debug bool) (*epub.Book, error) {
	r, sz, closeFn, err := openTargetReaderAt(t)
	if err != nil {
		return nil, err
	}
	defer closeFn()
	stopWatch := guard.WatchOperation(debug, "epub.Parse:"+filepath.Base(t.Name), 5*time.Second)
	book, err := epub.ParseReaderAt(t.Name, r, sz, true)
	stopWatch()
	return book, err
}

func (p *epubInspector) InspectInteractive(tty *term.TTY, t plugin.Target, env plugin.InspectEnv) (plugin.InspectResult, error) {
	book, err := p.parse(t, env.Cfg.Debug)
	if err != nil {
		// Fall through to generic ZIP archive inspector when malformed.
		return plugin.InspectResult{Handled: false}, nil
	}
	buf := buffer.FromBytes(t.Name+" [epub]", epub.RenderMarkdown(book))
	defer buf.Close()
	pEnv := env
	pEnv.Cfg.Wrap = true
	var language lang.Language = lang.Plain{}
	if env.Reg != nil {
		language = env.Reg.Detect("book.md", nil)
	}
	res, specs, err := RunPager(tty, buf, language, t.DiskPath, book, pEnv)
	if err != nil {
		return plugin.InspectResult{}, err
	}
	return plugin.InspectResult{Handled: true, UsedPager: true, PagerRes: res, DocMeta: book, ActionSpecs: specs}, nil
}

func (p *epubInspector) RenderCat(w io.Writer, t plugin.Target, env plugin.InspectEnv) (bool, error) {
	book, err := p.parse(t, env.Cfg.Debug)
	if err != nil {
		return false, nil
	}
	buf := buffer.FromBytes(t.Name+" [epub]", epub.RenderMarkdown(book))
	defer buf.Close()
	docCfg := env.Cfg
	if !docCfg.Pane.Enabled {
		docCfg.LineNumbers = false
	}
	var language lang.Language = lang.Plain{}
	if env.Reg != nil {
		language = env.Reg.Detect("book.md", nil)
	}
	return true, EmitBuffer(w, buf, language, docCfg, env.Host)
}

type archiveInspector struct{}

func (*archiveInspector) ID() string           { return "archive" }
func (*archiveInspector) Title() string        { return "ZIP & ISO 9660 Inspector" }
func (*archiveInspector) Group() string        { return plugin.GroupInspectors }
func (*archiveInspector) DefaultEnabled() bool { return true }
func (*archiveInspector) OnEnable() error      { return nil }
func (*archiveInspector) OnDisable()           {}

func (*archiveInspector) Sniff(t plugin.Target) bool {
	if archive.IsZip(t.Head) {
		return true
	}
	if t.Data != nil {
		return archive.IsISOAt(bytes.NewReader(t.Data))
	}
	return t.DiskPath != "" && archive.IsISOFile(t.DiskPath)
}

func (*archiveInspector) openListing(t plugin.Target) (*archive.Listing, error) {
	if archive.IsZip(t.Head) {
		if t.Data != nil {
			return archive.FromBytes(t.Name, t.Data)
		}
		return archive.Open(t.DiskPath)
	}
	if t.Data != nil {
		return archive.FromISOBytes(t.Name, t.Data)
	}
	return archive.OpenISO(t.DiskPath)
}

func (p *archiveInspector) InspectInteractive(tty *term.TTY, t plugin.Target, env plugin.InspectEnv) (plugin.InspectResult, error) {
	listing, err := p.openListing(t)
	if err != nil {
		if t.Data != nil {
			return plugin.InspectResult{Handled: false}, nil
		}
		return plugin.InspectResult{}, err
	}
	defer listing.Close()
	var onOpen func(string, []byte) error
	if env.ViewNested != nil {
		onOpen = func(name string, data []byte) error {
			return env.ViewNested(tty, name, data)
		}
	}
	act, err := archive.Run(tty, listing, env.Cfg, env.MultiFile, onOpen)
	if err != nil {
		return plugin.InspectResult{}, err
	}
	return plugin.InspectResult{Handled: true, BrowseAct: act}, nil
}

func (p *archiveInspector) RenderCat(w io.Writer, t plugin.Target, env plugin.InspectEnv) (bool, error) {
	listing, err := p.openListing(t)
	if err != nil {
		return false, err
	}
	defer listing.Close()
	if env.Cfg.Pane.Enabled {
		var ab bytes.Buffer
		_ = archive.RenderCat(&ab, listing, env.Cfg.NoColor)
		lineCfg := env.Cfg
		lineCfg.LineNumbers = false
		return true, EmitBuffer(w, buffer.FromBytes(t.Name, ab.Bytes()), lang.Plain{}, lineCfg, env.Host)
	}
	return true, archive.RenderCat(w, listing, env.Cfg.NoColor)
}

type audioInspector struct{}

func (*audioInspector) ID() string           { return "audio" }
func (*audioInspector) Title() string        { return "Audio Tag & Cover Card" }
func (*audioInspector) Group() string        { return plugin.GroupInspectors }
func (*audioInspector) DefaultEnabled() bool { return true }
func (*audioInspector) OnEnable() error      { return nil }
func (*audioInspector) OnDisable()           {}

func (*audioInspector) Sniff(t plugin.Target) bool {
	_, ok := audio.SniffFormat(t.Name, t.Head)
	return ok
}

func (*audioInspector) InspectInteractive(tty *term.TTY, t plugin.Target, env plugin.InspectEnv) (plugin.InspectResult, error) {
	r, sz, closeFn, err := openTargetReaderAt(t)
	if err != nil {
		return plugin.InspectResult{}, err
	}
	info, err := audio.ParseReaderAt(t.Name, r, sz)
	closeFn()
	if err != nil {
		if t.Data != nil {
			return plugin.InspectResult{Handled: false}, nil
		}
		return plugin.InspectResult{}, err
	}
	act, err := audio.Run(tty, info, env.Cfg, env.MultiFile)
	if err != nil {
		return plugin.InspectResult{}, err
	}
	return plugin.InspectResult{Handled: true, BrowseAct: act}, nil
}

func (*audioInspector) RenderCat(w io.Writer, t plugin.Target, env plugin.InspectEnv) (bool, error) {
	return renderMetaCat(w, t, env)
}

type imageInspector struct{}

func (*imageInspector) ID() string           { return "image" }
func (*imageInspector) Title() string        { return "Terminal Image Viewer" }
func (*imageInspector) Group() string        { return plugin.GroupInspectors }
func (*imageInspector) DefaultEnabled() bool { return true }
func (*imageInspector) OnEnable() error      { return nil }
func (*imageInspector) OnDisable()           {}

func (*imageInspector) Sniff(t plugin.Target) bool {
	if _, ok := imageview.SniffFormat(t.Head); ok {
		return true
	}
	return heic.Sniff(t.Head)
}

func (*imageInspector) InspectInteractive(tty *term.TTY, t plugin.Target, env plugin.InspectEnv) (plugin.InspectResult, error) {
	if heic.Sniff(t.Head) {
		return inspectHEICInteractive(tty, t, env)
	}
	raw := t.Data
	if raw == nil {
		var trunc bool
		var err error
		raw, _, trunc, err = buffer.ReadFileBounded(t.DiskPath, buffer.MaxNonRegularBytes)
		if err != nil {
			return plugin.InspectResult{}, err
		}
		if trunc {
			return plugin.InspectResult{}, fmt.Errorf("%s: image exceeds %d MiB safety limit", t.Name, buffer.MaxNonRegularBytes/(1024*1024))
		}
	}
	extras := buildViewerExtraKeys(env.Host, plugin.ViewerContext{
		Kind:     plugin.ViewerImage,
		Name:     t.Name,
		DiskPath: t.DiskPath,
		Data:     raw,
		Host:     env.Host,
		Reg:      env.Reg,
	}, env.Cfg, env.MultiFile)
	act, err := imageview.Run(tty, t.Name, raw, func() []string {
		return ExtractMetaLines(t.Name, raw, env.Reg, env.Host)
	}, env.Cfg, env.MultiFile, extras)
	if err != nil {
		return plugin.InspectResult{}, err
	}
	return plugin.InspectResult{Handled: true, BrowseAct: act}, nil
}

func (*imageInspector) RenderCat(w io.Writer, t plugin.Target, env plugin.InspectEnv) (bool, error) {
	return renderMetaCat(w, t, env)
}

func inspectHEICInteractive(tty *term.TTY, t plugin.Target, env plugin.InspectEnv) (plugin.InspectResult, error) {
	if t.DiskPath != "" && heic.DecodeTool() != "" {
		if pngBytes, err := heic.RenderPNG(t.DiskPath); err == nil {
			extras := buildViewerExtraKeys(env.Host, plugin.ViewerContext{
				Kind:     plugin.ViewerImage,
				Name:     t.Name,
				DiskPath: "",
				Data:     pngBytes,
				Host:     env.Host,
				Reg:      env.Reg,
			}, env.Cfg, env.MultiFile)
			act, err := imageview.Run(tty, t.Name, pngBytes, func() []string {
				return ExtractMetaLines(t.DiskPath, nil, env.Reg, env.Host)
			}, env.Cfg, env.MultiFile, extras)
			if err != nil {
				return plugin.InspectResult{}, err
			}
			return plugin.InspectResult{Handled: true, BrowseAct: act}, nil
		}
	}
	var out bytes.Buffer
	if ok, err := renderMetaCat(&out, t, env); !ok || err != nil {
		return plugin.InspectResult{Handled: false}, nil
	}
	out.WriteString("\nNote: Install heif-convert / heif-dec (libheif-examples) or use macOS sips for visual HEIC preview.\n")
	buf := buffer.FromBytes(t.Name+" [heic]", out.Bytes())
	defer buf.Close()
	res, specs, err := RunPager(tty, buf, lang.Plain{}, t.DiskPath, nil, env)
	if err != nil {
		return plugin.InspectResult{}, err
	}
	return plugin.InspectResult{Handled: true, UsedPager: true, PagerRes: res, ActionSpecs: specs}, nil
}

type pdfInspector struct{}

func (*pdfInspector) ID() string           { return "pdf" }
func (*pdfInspector) Title() string        { return "PDF Text & Metadata" }
func (*pdfInspector) Group() string        { return plugin.GroupInspectors }
func (*pdfInspector) DefaultEnabled() bool { return true }
func (*pdfInspector) OnEnable() error      { return nil }
func (*pdfInspector) OnDisable()           {}

func (*pdfInspector) Sniff(t plugin.Target) bool {
	return pdfview.Sniff(t.Head)
}

func parsePDFTarget(t plugin.Target, env plugin.InspectEnv) (*pdfview.Document, bool, error) {
	r, sz, closeFn, err := openTargetReaderAt(t)
	if err != nil {
		return nil, false, err
	}
	defer closeFn()
	stopWatch := guard.WatchOperation(env.Cfg.Debug, "pdf.Parse:"+filepath.Base(t.Name), 5*time.Second)
	doc, err := pdfview.ParseReaderAt(t.Name, r, sz, true)
	stopWatch()
	if err != nil {
		return nil, false, err
	}
	allowVisual := env.Host == nil || env.Host.IsEnabled("pdf_visual")
	if allowVisual && t.DiskPath != "" {
		pdfview.EnrichFromPoppler(t.DiskPath, doc)
	}
	return doc, allowVisual, nil
}

func (*pdfInspector) InspectInteractive(tty *term.TTY, t plugin.Target, env plugin.InspectEnv) (plugin.InspectResult, error) {
	doc, allowVisual, err := parsePDFTarget(t, env)
	if err != nil {
		return plugin.InspectResult{Handled: false}, nil
	}
	buf := buffer.FromBytes(t.Name+" [pdf]", pdfview.RenderTextWithOptions(doc, allowVisual))
	defer buf.Close()
	res, specs, err := RunPager(tty, buf, lang.Plain{}, t.DiskPath, doc, env)
	if err != nil {
		return plugin.InspectResult{}, err
	}
	return plugin.InspectResult{Handled: true, UsedPager: true, PagerRes: res, DocMeta: doc, ActionSpecs: specs}, nil
}

func emitPDFCat(w io.Writer, name string, doc *pdfview.Document, allowVisual bool, env plugin.InspectEnv) error {
	buf := buffer.FromBytes(name+" [pdf]", pdfview.RenderTextWithOptions(doc, allowVisual))
	defer buf.Close()
	return EmitBuffer(w, buf, lang.Plain{}, env.Cfg, env.Host)
}

func (*pdfInspector) RenderCat(w io.Writer, t plugin.Target, env plugin.InspectEnv) (bool, error) {
	doc, allowVisual, err := parsePDFTarget(t, env)
	if err != nil {
		return false, nil
	}
	return true, emitPDFCat(w, t.Name, doc, allowVisual, env)
}

type torrentInspector struct{}

func (*torrentInspector) ID() string           { return "torrent" }
func (*torrentInspector) Title() string        { return "BitTorrent Summary" }
func (*torrentInspector) Group() string        { return plugin.GroupInspectors }
func (*torrentInspector) DefaultEnabled() bool { return true }
func (*torrentInspector) OnEnable() error      { return nil }
func (*torrentInspector) OnDisable()           {}

func (*torrentInspector) Sniff(t plugin.Target) bool {
	return torrent.Sniff(t.Name, t.Head) && t.Size > 0 && t.Size <= 16*1024*1024
}

func (*torrentInspector) parse(t plugin.Target) (*torrent.Info, error) {
	if t.Data != nil {
		return torrent.Parse(t.Data)
	}
	r, sz, closeFn, err := openTargetReaderAt(t)
	if err != nil {
		return nil, err
	}
	defer closeFn()
	raw := make([]byte, sz)
	n, err := r.ReadAt(raw, 0)
	if err != nil && err != io.EOF {
		return nil, err
	}
	return torrent.Parse(raw[:n])
}

func (p *torrentInspector) InspectInteractive(tty *term.TTY, t plugin.Target, env plugin.InspectEnv) (plugin.InspectResult, error) {
	ti, err := p.parse(t)
	if err != nil {
		return plugin.InspectResult{Handled: false}, nil
	}
	buf := buffer.FromBytes(t.Name+" [torrent]", torrent.RenderSummary(ti))
	defer buf.Close()
	res, specs, err := RunPager(tty, buf, lang.Plain{}, t.DiskPath, nil, env)
	if err != nil {
		return plugin.InspectResult{}, err
	}
	return plugin.InspectResult{Handled: true, UsedPager: true, PagerRes: res, ActionSpecs: specs}, nil
}

func (p *torrentInspector) RenderCat(w io.Writer, t plugin.Target, env plugin.InspectEnv) (bool, error) {
	ti, err := p.parse(t)
	if err != nil {
		return false, nil
	}
	buf := buffer.FromBytes(t.Name+" [torrent]", torrent.RenderSummary(ti))
	defer buf.Close()
	return true, EmitBuffer(w, buf, lang.Plain{}, env.Cfg, env.Host)
}

// ---------------------------------------------------------------------------
// 2. Transforms & Views
// ---------------------------------------------------------------------------

type langTransformPlugin struct {
	basePlugin
	langName string
	tr       lang.Transformer
	autoFn   func(cfg config.Config, pcfg plugin.PluginConfig) bool
}

func newLangTransform(id, title string, l interface {
	lang.Language
	lang.Transformer
}, autoFn func(config.Config, plugin.PluginConfig) bool) plugin.Plugin {
	return &langTransformPlugin{
		basePlugin: basePlugin{
			id:        id,
			title:     title,
			group:     plugin.GroupTransforms,
			defaultOn: true,
		},
		langName: l.Name(),
		tr:       l,
		autoFn:   autoFn,
	}
}

func (p *langTransformPlugin) ConfigHint(pcfg plugin.PluginConfig) string {
	mode := strings.TrimSpace(pcfg.Mode)
	if mode == "" {
		if p.id == "csv_table" {
			mode = "auto"
		} else {
			mode = "manual"
		}
	}
	return fmt.Sprintf("config.json: mode=%s (auto|manual)", mode)
}

func (p *langTransformPlugin) ValidateConfig(pcfg plugin.PluginConfig) error {
	switch strings.ToLower(strings.TrimSpace(pcfg.Mode)) {
	case "", "auto", "manual":
		return nil
	default:
		return fmt.Errorf("invalid mode %q (supported: auto, manual)", pcfg.Mode)
	}
}

func (p *langTransformPlugin) MatchTransform(_ string, language lang.Language) bool {
	return language != nil && language.Name() == p.langName
}

func (p *langTransformPlugin) ToggleKey() rune                    { return p.tr.ToggleKey() }
func (p *langTransformPlugin) ToggleLabel() string                { return p.tr.ToggleLabel() }
func (p *langTransformPlugin) Transform(b []byte) ([]byte, error) { return p.tr.Transform(b) }

func (p *langTransformPlugin) AutoApply(cfg config.Config, pcfg plugin.PluginConfig) bool {
	if p.autoFn == nil {
		return false
	}
	return p.autoFn(cfg, pcfg)
}

// ---------------------------------------------------------------------------
// 3. Media & External Tools
// ---------------------------------------------------------------------------

type epubCoverPlugin struct{}

func (*epubCoverPlugin) ID() string           { return "epub_cover" }
func (*epubCoverPlugin) Title() string        { return "EPUB Cover Art View (v)" }
func (*epubCoverPlugin) Group() string        { return plugin.GroupHelpers }
func (*epubCoverPlugin) DefaultEnabled() bool { return true }
func (*epubCoverPlugin) OnEnable() error      { return nil }
func (*epubCoverPlugin) OnDisable()           {}

func (*epubCoverPlugin) ViewerActions(vctx plugin.ViewerContext) []plugin.ActionSpec {
	if vctx.Kind != plugin.ViewerPager {
		return nil
	}
	book, ok := vctx.Meta.(*epub.Book)
	if !ok || book == nil || len(book.CoverData) == 0 {
		return nil
	}
	targetPath := vctx.DiskPath
	if targetPath == "" {
		targetPath = vctx.Name
	}
	return []plugin.ActionSpec{{
		Key:      'v',
		Hint:     "v:visual",
		HelpLine: "v                Visual cover art view",
		Run: func(tty *term.TTY, cfg config.Config, _ bool) (plugin.ActionOutcome, error) {
			covCfg := cfg
			covCfg.Browse = false
			coverTitle := filepath.Base(targetPath) + " [cover]"
			for {
				extras := buildViewerExtraKeys(vctx.Host, plugin.ViewerContext{
					Kind: plugin.ViewerImage,
					Name: coverTitle,
					Data: book.CoverData,
					Host: vctx.Host,
					Reg:  vctx.Reg,
				}, covCfg, false)
				act, _ := imageview.Run(tty, coverTitle, book.CoverData, func() []string {
					return ExtractMetaLines(targetPath, nil, vctx.Reg, vctx.Host)
				}, covCfg, false, extras)
				if act == nav.BrowseOpenPlugins && vctx.Host != nil {
					_ = plugin.RunDrawer(tty, vctx.Host, covCfg)
					if vctx.Host.IsEnabled("epub_cover") {
						continue
					}
				}
				return plugin.ActionOutcome{}, nil
			}
		},
	}}
}

type pdfVisualPlugin struct{}

func (*pdfVisualPlugin) ID() string           { return "pdf_visual" }
func (*pdfVisualPlugin) Title() string        { return "PDF Visual Pages & Poppler (v)" }
func (*pdfVisualPlugin) Group() string        { return plugin.GroupHelpers }
func (*pdfVisualPlugin) DefaultEnabled() bool { return true }
func (*pdfVisualPlugin) OnEnable() error      { return nil }
func (*pdfVisualPlugin) OnDisable()           {}

func (*pdfVisualPlugin) Status() string {
	if tool := pdfview.VisualTool(); tool != "" {
		return tool
	}
	return "no pdftoppm/mutool"
}

func (*pdfVisualPlugin) ViewerActions(vctx plugin.ViewerContext) []plugin.ActionSpec {
	if vctx.Kind != plugin.ViewerPager {
		return nil
	}
	doc, ok := vctx.Meta.(*pdfview.Document)
	if !ok || doc == nil || vctx.DiskPath == "" {
		return nil
	}
	pdfPath := vctx.DiskPath
	return []plugin.ActionSpec{{
		Key:      'v',
		Hint:     "v:visual",
		HelpLine: "v                Visual PDF page view",
		Run: func(tty *term.TTY, cfg config.Config, multiFile bool) (plugin.ActionOutcome, error) {
			if pdfview.VisualTool() == "" {
				return plugin.ActionOutcome{
					StatusMsg: "visual PDF requires pdftoppm (brew install poppler) or mutool",
				}, nil
			}
			curPage := 1
			for {
				extras := buildViewerExtraKeys(vctx.Host, plugin.ViewerContext{
					Kind:       plugin.ViewerPDFVisual,
					Name:       pdfPath,
					DiskPath:   pdfPath,
					Meta:       doc,
					PageGetter: func() int { return curPage },
					Host:       vctx.Host,
					Reg:        vctx.Reg,
				}, cfg, multiFile)
				vAct, err := pdfview.RunVisualAtPage(tty, pdfPath, doc, &curPage, cfg, multiFile, extras)
				if err != nil {
					return plugin.ActionOutcome{
						StatusMsg: "visual PDF error: " + err.Error(),
					}, nil
				}
				if vAct == nav.BrowseOpenPlugins && vctx.Host != nil {
					_ = plugin.RunDrawer(tty, vctx.Host, cfg)
					if vctx.Host.IsEnabled("pdf_visual") {
						continue
					}
					return plugin.ActionOutcome{}, nil
				}
				if vAct == nav.BrowseSwitchToText {
					return plugin.ActionOutcome{}, nil
				}
				return plugin.ActionOutcome{
					BrowseAct:  vAct,
					ExitViewer: true,
				}, nil
			}
		},
	}}
}

type exifMetaPlugin struct{}

func (*exifMetaPlugin) ID() string           { return "exif_meta" }
func (*exifMetaPlugin) Title() string        { return "Image EXIF & PNG Chunks" }
func (*exifMetaPlugin) Group() string        { return plugin.GroupHelpers }
func (*exifMetaPlugin) DefaultEnabled() bool { return true }
func (*exifMetaPlugin) OnEnable() error      { return nil }
func (*exifMetaPlugin) OnDisable()           {}
