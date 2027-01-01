package builtins

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/guard"
	imageview "github.com/ramayac/filelens/internal/image"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/meta"
	"github.com/ramayac/filelens/internal/nav"
	"github.com/ramayac/filelens/internal/ocr"
	"github.com/ramayac/filelens/internal/pager"
	pdfview "github.com/ramayac/filelens/internal/pdf"
	"github.com/ramayac/filelens/internal/plugin"
	"github.com/ramayac/filelens/internal/term"
)

const maxOCRPDFPages = 5 // safety cap for multi-page scanned PDF OCR

type ocrPlugin struct {
	host *plugin.Host
}

func (*ocrPlugin) ID() string           { return "ocr" }
func (*ocrPlugin) Title() string        { return "Image & PDF OCR (picgrep)" }
func (*ocrPlugin) Group() string        { return plugin.GroupHelpers }
func (*ocrPlugin) DefaultEnabled() bool { return true }
func (*ocrPlugin) OnEnable() error      { return nil }
func (*ocrPlugin) OnDisable()           {}

func (p *ocrPlugin) picgrepBin() string {
	if p == nil || p.host == nil {
		return ""
	}
	return p.host.Config().PicgrepBin
}

func (p *ocrPlugin) Status() string {
	if ocr.Available(p.picgrepBin()) {
		return "picgrep"
	}
	return "no picgrep"
}

func parseOCRMinConf(pcfg plugin.PluginConfig) (float64, error) {
	raw, ok := pcfg.Options["min_conf"]
	if !ok {
		return 0, nil
	}
	var v float64
	if err := json.Unmarshal(raw, &v); err != nil || v < 0 || v > 1 {
		return 0, fmt.Errorf("options.min_conf must be a number between 0.0 and 1.0")
	}
	return v, nil
}

func (*ocrPlugin) ValidateConfig(pcfg plugin.PluginConfig) error {
	_, err := parseOCRMinConf(pcfg)
	return err
}

func resolveOCRMinConf(host *plugin.Host) float64 {
	if host == nil {
		return 0
	}
	v, err := parseOCRMinConf(host.PluginConfig("ocr"))
	if err != nil {
		return 0
	}
	return v
}

func resolvePicgrepBin(host *plugin.Host, cfg config.Config) string {
	if cfg.PicgrepBin != "" {
		return cfg.PicgrepBin
	}
	if host != nil {
		return host.Config().PicgrepBin
	}
	return ""
}

func extractTargetOCR(diskPath, name string, data []byte, customBin string, minConf float64, debug bool) (*ocr.Result, error) {
	stopWatch := guard.WatchOperation(debug, "ocr.Extract:"+filepath.Base(name), 20*time.Second)
	defer stopWatch()
	if diskPath != "" {
		return ocr.Extract(diskPath, customBin, minConf)
	}
	return ocr.ExtractBytes(name, data, customBin, minConf)
}

func runOCRPager(tty *term.TTY, title string, content []byte, cfg config.Config) (plugin.ActionOutcome, error) {
	pCfg := cfg
	pCfg.Browse = false
	pCfg.Wrap = true
	buf := buffer.FromBytes(title+" [ocr]", content)
	defer buf.Close()

	p := pager.New(buf, lang.Plain{}, pCfg, pager.Options{
		CanBack: true,
		ExtraActions: []pager.ExtraAction{
			{Key: 'o', Hint: "o:back", HelpLine: "o / v / q        Return to visual view"},
			{Key: 'v', Hint: "", HelpLine: ""},
		},
	})
	res, err := p.Run(tty)
	if err != nil {
		return plugin.ActionOutcome{}, err
	}
	switch res.Action {
	case pager.ActionOpenPlugins:
		return plugin.ActionOutcome{BrowseAct: nav.BrowseOpenPlugins, ExitViewer: true}, nil
	case pager.ActionQuit, pager.ActionBack:
		return plugin.ActionOutcome{}, nil
	case pager.ActionPluginKey:
		// 'o' and 'v' toggle back to the caller visual view.
		return plugin.ActionOutcome{}, nil
	default:
		return plugin.ActionOutcome{}, nil
	}
}

func (p *ocrPlugin) ViewerActions(vctx plugin.ViewerContext) []plugin.ActionSpec {
	minConf := resolveOCRMinConf(vctx.Host)

	switch vctx.Kind {
	case plugin.ViewerImage:
		// Cache OCR result across 'b' box toggles and 'o' text views for the current image session.
		var cached *ocr.Result
		ensureOCR := func(customBin string, debug bool) (*ocr.Result, error) {
			if cached != nil {
				return cached, nil
			}
			res, err := extractTargetOCR(vctx.DiskPath, vctx.Name, vctx.Data, customBin, minConf, debug)
			if err != nil {
				return nil, err
			}
			cached = res
			return res, nil
		}

		return []plugin.ActionSpec{
			{
				Key:      'o',
				Hint:     "o:ocr",
				HelpLine: "o                Extract & search OCR text (picgrep)",
				Run: func(tty *term.TTY, cfg config.Config, _ bool) (plugin.ActionOutcome, error) {
					res, err := ensureOCR(resolvePicgrepBin(vctx.Host, cfg), cfg.Debug)
					if err != nil {
						return plugin.ActionOutcome{StatusMsg: err.Error()}, nil
					}
					return runOCRPager(tty, filepath.Base(vctx.Name), ocr.RenderReport(filepath.Base(vctx.Name), res), cfg)
				},
			},
			{
				Key:      'b',
				Hint:     "b:box",
				HelpLine: "b                Toggle picgrep OCR bounding boxes",
				ToggleOverlay: func(img image.Image) (image.Image, string, string, error) {
					if img == nil {
						return nil, "", "", nil
					}
					var hostCfg config.Config
					if vctx.Host != nil {
						hostCfg = vctx.Host.Config()
					}
					res, err := ensureOCR(resolvePicgrepBin(vctx.Host, hostCfg), hostCfg.Debug)
					if err != nil {
						return nil, "", "", err
					}
					return annotateOCRImage(img, res)
				},
			},
		}

	case plugin.ViewerPDFVisual:
		if vctx.DiskPath == "" {
			return nil
		}
		cachedByPage := make(map[int]*ocr.Result)
		ensurePageOCR := func(page int, customBin string, debug bool) (*ocr.Result, error) {
			if res, ok := cachedByPage[page]; ok {
				return res, nil
			}
			if !ocr.Available(customBin) {
				return nil, ocr.ErrUnavailable
			}
			res, err := ocrPDFPage(vctx.DiskPath, page, customBin, minConf, debug)
			if err != nil {
				return nil, err
			}
			cachedByPage[page] = res
			return res, nil
		}
		activePage := func() int {
			if vctx.PageGetter != nil {
				return max(vctx.PageGetter(), 1)
			}
			return 1
		}
		return []plugin.ActionSpec{
			{
				Key:      'o',
				Hint:     "o:ocr",
				HelpLine: "o                Extract OCR text on current PDF page (picgrep)",
				Run: func(tty *term.TTY, cfg config.Config, _ bool) (plugin.ActionOutcome, error) {
					page := activePage()
					res, err := ensurePageOCR(page, resolvePicgrepBin(vctx.Host, cfg), cfg.Debug)
					if err != nil {
						return plugin.ActionOutcome{StatusMsg: err.Error()}, nil
					}
					label := fmt.Sprintf("%s [page %d]", filepath.Base(vctx.DiskPath), page)
					return runOCRPager(tty, label, ocr.RenderReport(label, res), cfg)
				},
			},
			{
				Key:      'b',
				Hint:     "b:box",
				HelpLine: "b                Toggle picgrep OCR bounding boxes on current page",
				ToggleOverlay: func(img image.Image) (image.Image, string, string, error) {
					if img == nil {
						return nil, "", "", nil
					}
					var hostCfg config.Config
					if vctx.Host != nil {
						hostCfg = vctx.Host.Config()
					}
					res, err := ensurePageOCR(activePage(), resolvePicgrepBin(vctx.Host, hostCfg), hostCfg.Debug)
					if err != nil {
						return nil, "", "", err
					}
					return annotateOCRImage(img, res)
				},
			},
		}

	case plugin.ViewerPager:
		doc, ok := vctx.Meta.(*pdfview.Document)
		if !ok || doc == nil || vctx.DiskPath == "" || doc.NumPages <= 0 {
			return nil
		}
		return []plugin.ActionSpec{{
			Key:      'o',
			Hint:     "o:ocr",
			HelpLine: "o                OCR PDF pages via pdftoppm/mutool + picgrep",
			Run: func(tty *term.TTY, cfg config.Config, _ bool) (plugin.ActionOutcome, error) {
				bin := resolvePicgrepBin(vctx.Host, cfg)
				if !ocr.Available(bin) {
					return plugin.ActionOutcome{StatusMsg: ocr.ErrUnavailable.Error()}, nil
				}
				if pdfview.VisualTool() == "" {
					return plugin.ActionOutcome{StatusMsg: "PDF OCR requires pdftoppm (poppler) or mutool (mupdf)"}, nil
				}
				report, err := renderScannedPDFOCRReport(vctx.DiskPath, doc.NumPages, bin, minConf, cfg.Debug)
				if err != nil {
					return plugin.ActionOutcome{StatusMsg: err.Error()}, nil
				}
				return runOCRPager(tty, filepath.Base(vctx.DiskPath), report, cfg)
			},
		}}
	}
	return nil
}

// EnrichMeta attaches picgrep OCR properties to image and scanned PDF metadata
// when --ocr / FILELENS_OCR is active.
func (p *ocrPlugin) EnrichMeta(t meta.EnrichTarget, info *meta.Info) {
	if p == nil || p.host == nil || info == nil {
		return
	}
	hostCfg := p.host.Config()
	if !hostCfg.OCR {
		return
	}
	if info.Properties == nil {
		info.Properties = make(map[string]string)
	}
	minConf := resolveOCRMinConf(p.host)

	if _, ok := imageview.SniffFormat(t.Head); ok {
		res, err := extractTargetOCR(t.DiskPath, t.Name, t.Data, hostCfg.PicgrepBin, minConf, hostCfg.Debug)
		if err != nil {
			info.Properties["ocr_error"] = err.Error()
			return
		}
		recordOCRProperties(info, res.Backend, res.Pack, res.Spans, res.Text)
		return
	}

	if pdfview.Sniff(t.Head) {
		p.enrichScannedPDFMeta(t, info, hostCfg, minConf)
	}
}

func recordOCRProperties(info *meta.Info, backend, pack string, spans []ocr.Span, text string) {
	info.Properties["ocr_backend"] = backend
	if pack != "" {
		info.Properties["ocr_pack"] = pack
	}
	info.Properties["ocr_spans"] = strconv.Itoa(len(spans))
	if text != "" {
		info.Properties["ocr_text"] = text
	}
	if len(spans) > 0 {
		var regions []string
		seen := make(map[string]bool)
		for _, sp := range spans {
			if sp.Region != "" && !seen[sp.Region] {
				seen[sp.Region] = true
				regions = append(regions, sp.Region)
			}
		}
		slices.Sort(regions)
		if len(regions) > 0 {
			info.Properties["ocr_regions"] = strings.Join(regions, ", ")
		}
	}
}

func hasPDFText(doc *pdfview.Document) bool {
	if doc == nil {
		return false
	}
	for _, pt := range doc.Pages {
		if strings.TrimSpace(pt) != "" {
			return true
		}
	}
	return false
}

func withPDFDiskPath(diskPath string, data []byte, fn func(pdfPath string) error) error {
	if diskPath != "" {
		return fn(diskPath)
	}
	if len(data) == 0 {
		return nil
	}
	tmpDir, err := os.MkdirTemp("", "filelens-pdf-ocr-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	tmpPDF := filepath.Join(tmpDir, "input.pdf")
	if err := os.WriteFile(tmpPDF, data, 0o600); err != nil {
		return err
	}
	return fn(tmpPDF)
}

func ocrPDFPages(pdfPath string, numPages int, customBin string, minConf float64, debug bool, failFast bool) ([]*ocr.Result, error) {
	limit := min(numPages, maxOCRPDFPages)
	results := make([]*ocr.Result, limit)
	for page := 1; page <= limit; page++ {
		res, err := ocrPDFPage(pdfPath, page, customBin, minConf, debug)
		if err != nil {
			if failFast {
				return nil, err
			}
			continue
		}
		results[page-1] = res
	}
	return results, nil
}

func (p *ocrPlugin) enrichScannedPDFMeta(t meta.EnrichTarget, info *meta.Info, hostCfg config.Config, minConf float64) {
	err := withPDFDiskPath(t.DiskPath, t.Data, func(pdfPath string) error {
		doc, _, err := parsePDFTarget(
			plugin.Target{Name: t.Name, DiskPath: pdfPath, Regular: true},
			plugin.InspectEnv{Cfg: hostCfg, Host: p.host},
		)
		if err != nil || doc == nil || hasPDFText(doc) || doc.NumPages <= 0 {
			return err
		}
		if !ocr.Available(hostCfg.PicgrepBin) {
			return ocr.ErrUnavailable
		}
		if pdfview.VisualTool() == "" {
			return fmt.Errorf("PDF OCR requires pdftoppm (poppler) or mutool (mupdf)")
		}
		results, err := ocrPDFPages(pdfPath, doc.NumPages, hostCfg.PicgrepBin, minConf, hostCfg.Debug, true)
		if err != nil {
			return err
		}
		var allSpans []ocr.Span
		var pageTexts []string
		pack := ""
		for _, res := range results {
			if res == nil {
				continue
			}
			if pack == "" && res.Pack != "" {
				pack = res.Pack
			}
			allSpans = append(allSpans, res.Spans...)
			if res.Text != "" {
				pageTexts = append(pageTexts, res.Text)
			}
		}
		info.Properties["ocr_pages"] = fmt.Sprintf("%d/%d", len(results), doc.NumPages)
		recordOCRProperties(info, "picgrep", pack, allSpans, strings.Join(pageTexts, "\n\n"))
		return nil
	})
	if err != nil {
		info.Properties["ocr_error"] = err.Error()
	}
}

// RenderCatOverride implements plugin.CatOverridePlugin so --ocr --cat renders plain OCR text
// for images and populates OCR text on scanned PDFs without coupling imageInspector or pdfInspector.
func (p *ocrPlugin) RenderCatOverride(w io.Writer, t plugin.Target, env plugin.InspectEnv) (bool, error) {
	if !env.Cfg.OCR {
		return false, nil
	}
	bin := resolvePicgrepBin(env.Host, env.Cfg)
	minConf := resolveOCRMinConf(env.Host)

	if _, ok := imageview.SniffFormat(t.Head); ok {
		if env.Host != nil && !env.Host.IsEnabled("image") {
			return false, nil
		}
		res, err := extractTargetOCR(t.DiskPath, t.Name, t.Data, bin, minConf, env.Cfg.Debug)
		if err != nil {
			return true, err
		}
		var out []byte
		if res.Text != "" {
			out = []byte(res.Text + "\n")
		}
		buf := buffer.FromBytes(t.Name, out)
		defer buf.Close()
		lineCfg := env.Cfg
		if !lineCfg.Pane.Enabled {
			lineCfg.LineNumbers = false
		}
		return true, EmitBuffer(w, buf, lang.Plain{}, lineCfg, env.Host)
	}

	if pdfview.Sniff(t.Head) {
		if env.Host != nil && !env.Host.IsEnabled("pdf") {
			return false, nil
		}
		if !ocr.Available(bin) || pdfview.VisualTool() == "" {
			return false, nil
		}
		doc, allowVisual, err := parsePDFTarget(t, env)
		if err != nil || doc == nil || hasPDFText(doc) || doc.NumPages <= 0 {
			return false, nil
		}
		_ = withPDFDiskPath(t.DiskPath, t.Data, func(pdfPath string) error {
			results, _ := ocrPDFPages(pdfPath, doc.NumPages, bin, minConf, env.Cfg.Debug, false)
			if len(doc.Pages) < len(results) {
				doc.Pages = make([]string, len(results))
			}
			for i, res := range results {
				if res != nil && res.Text != "" {
					doc.Pages[i] = res.Text
				}
			}
			return nil
		})
		buf := buffer.FromBytes(t.Name+" [pdf]", pdfview.RenderTextWithOptions(doc, allowVisual))
		defer buf.Close()
		return true, EmitBuffer(w, buf, lang.Plain{}, env.Cfg, env.Host)
	}

	return false, nil
}

func annotateOCRImage(img image.Image, res *ocr.Result) (image.Image, string, string, error) {
	if res == nil || len(res.Spans) == 0 {
		return img, "ocr:0", "OCR: no readable text detected", nil
	}
	annotated := ocr.DrawBoxes(img, res.Spans)
	badge := fmt.Sprintf("ocr:%d", len(res.Spans))
	msg := fmt.Sprintf("OCR boxes: %d span(s) via picgrep", len(res.Spans))
	return annotated, badge, msg, nil
}

func ocrPDFPage(pdfPath string, page int, customBin string, minConf float64, debug bool) (*ocr.Result, error) {
	label := fmt.Sprintf("%s#p%d", filepath.Base(pdfPath), page)
	stopWatch := guard.WatchOperation(debug, "ocr.PDFPage:"+label, 30*time.Second)
	defer stopWatch()

	var res *ocr.Result
	err := pdfview.WithRenderedPagePNG(pdfPath, page, func(pngPath string) error {
		var oerr error
		res, oerr = ocr.Extract(pngPath, customBin, minConf)
		return oerr
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func renderScannedPDFOCRReport(pdfPath string, numPages int, customBin string, minConf float64, debug bool) ([]byte, error) {
	results, err := ocrPDFPages(pdfPath, numPages, customBin, minConf, debug, true)
	if err != nil {
		return nil, err
	}
	limit := len(results)
	var b bytes.Buffer
	fmt.Fprintf(&b, "PDF OCR: %s — %d of %d page(s) via %s + picgrep\n\n",
		filepath.Base(pdfPath), limit, numPages, pdfview.VisualTool())
	for i, res := range results {
		page := i + 1
		spanCount := 0
		txt := ""
		if res != nil {
			spanCount = len(res.Spans)
			txt = res.Text
		}
		fmt.Fprintf(&b, "── Page %d / %d (%d span(s)) ──────────────────────────────\n", page, numPages, spanCount)
		if txt != "" {
			b.WriteString(txt)
			b.WriteByte('\n')
		} else {
			b.WriteString("(no readable text detected)\n")
		}
		b.WriteByte('\n')
	}
	if numPages > limit {
		fmt.Fprintf(&b, "... capped after %d of %d pages (open visual view 'v' and press 'o' on later pages) ...\n", limit, numPages)
	}
	return b.Bytes(), nil
}
