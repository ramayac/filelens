package builtins

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/lang/all"
	"github.com/ramayac/filelens/internal/meta"
	"github.com/ramayac/filelens/internal/nav"
	pdfview "github.com/ramayac/filelens/internal/pdf"
	"github.com/ramayac/filelens/internal/plugin"
	"github.com/ramayac/filelens/internal/term"
)

func buildMinimalEPUBBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	fw, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("application/epub+zip"))

	cw, _ := zw.Create("META-INF/container.xml")
	_, _ = cw.Write([]byte(`<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`))

	ow, _ := zw.Create("content.opf")
	_, _ = ow.Write([]byte(`<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="2.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Plugin Test Book</dc:title></metadata><manifest><item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c1"/></spine></package>`))

	chw, _ := zw.Create("ch1.xhtml")
	_, _ = chw.Write([]byte(`<html><body><h1>Chapter One</h1><p>Hello from EPUB plugin.</p></body></html>`))

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildPNGWithTextChunk(t *testing.T, key, val string) []byte {
	t.Helper()
	var rawPNG bytes.Buffer
	if err := png.Encode(&rawPNG, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	src := rawPNG.Bytes()
	// Insert a tEXt chunk right before IEND (last 12 bytes)
	iend := src[len(src)-12:]
	prefix := src[:len(src)-12]
	payload := append([]byte(key), 0)
	payload = append(payload, []byte(val)...)

	var out bytes.Buffer
	out.Write(prefix)
	_ = binary.Write(&out, binary.BigEndian, uint32(len(payload)))
	crc := crc32.NewIEEE()
	_, _ = crc.Write([]byte("tEXt"))
	_, _ = crc.Write(payload)
	out.WriteString("tEXt")
	out.Write(payload)
	_ = binary.Write(&out, binary.BigEndian, crc.Sum32())
	out.Write(iend)
	return out.Bytes()
}

func buildSimplePDFWithText(text string) []byte {
	var buf bytes.Buffer
	var offsets []int
	buf.WriteString("%PDF-1.4\n")
	writeObj := func(num int, body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	stream := ""
	if text != "" {
		stream = fmt.Sprintf("BT /F1 12 Tf 72 720 Td (%s) Tj ET", text)
	}
	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	writeObj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>")
	writeObj(4, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	writeObj(5, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	xrefPos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefPos)
	return buf.Bytes()
}

type customEnricherPlugin struct{}

func (*customEnricherPlugin) ID() string           { return "test_enricher" }
func (*customEnricherPlugin) Title() string        { return "Test Enricher" }
func (*customEnricherPlugin) Group() string        { return plugin.GroupHelpers }
func (*customEnricherPlugin) DefaultEnabled() bool { return true }
func (*customEnricherPlugin) OnEnable() error      { return nil }
func (*customEnricherPlugin) OnDisable()           {}
func (*customEnricherPlugin) EnrichMeta(_ meta.EnrichTarget, info *meta.Info) {
	info.Properties["custom_plugin_tag"] = "active"
}

func TestDefaultHostInspectorsFallbackAndTransforms(t *testing.T) {
	host := NewDefaultHost()
	reg := all.DefaultRegistry()
	cfg := config.Default()
	cfg.NoColor = true

	// 1. EPUB enabled -> renders book Markdown; EPUB disabled -> falls through to ZIP archive listing!
	epubBytes := buildMinimalEPUBBytes(t)
	epubTarget := plugin.Target{
		Name: "sample.epub",
		Head: epubBytes,
		Data: epubBytes,
		Size: int64(len(epubBytes)),
	}
	env := plugin.InspectEnv{Cfg: cfg, Reg: reg, Host: host}

	var outBook bytes.Buffer
	handled, err := host.RenderCat(&outBook, epubTarget, env)
	if !handled || err != nil || !strings.Contains(outBook.String(), "Hello from EPUB plugin.") {
		t.Fatalf("expected EPUB markdown output when epub enabled, handled=%v err=%v out=%q", handled, err, outBook.String())
	}

	if _, err := host.SetEnabled("epub", false, ""); err != nil {
		t.Fatal(err)
	}
	var outZip bytes.Buffer
	handled, err = host.RenderCat(&outZip, epubTarget, env)
	if !handled || err != nil || !strings.Contains(outZip.String(), "META-INF/container.xml") {
		t.Fatalf("expected fallback to ZIP archive listing when epub disabled, handled=%v err=%v out=%q", handled, err, outZip.String())
	}

	// 2. CSV transform plugin enabled vs disabled
	csvBuf := buffer.FromBytes("scores.csv", []byte("name,score\nalice,99\n"))
	csvLang := reg.Detect("scores.csv", csvBuf.Line(0))

	var outTable bytes.Buffer
	if err := EmitBuffer(&outTable, csvBuf, csvLang, cfg, host); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(outTable.String(), "┌") {
		t.Fatalf("expected Unicode table when csv_table enabled, got:\n%s", outTable.String())
	}

	if _, err := host.SetEnabled("csv_table", false, ""); err != nil {
		t.Fatal(err)
	}
	var outRawCSV bytes.Buffer
	if err := EmitBuffer(&outRawCSV, csvBuf, csvLang, cfg, host); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(outRawCSV.String(), "┌") || !strings.Contains(outRawCSV.String(), "name,score") {
		t.Fatalf("expected raw CSV when csv_table disabled, got:\n%s", outRawCSV.String())
	}

	// 3. exif_meta toggle & custom MetaEnricherPlugin
	host.Register(&customEnricherPlugin{})
	pngBytes := buildPNGWithTextChunk(t, "Author", "Rodrigo")

	infoOn, err := meta.ExtractWithOptions("pic.png", pngBytes, reg, host.MetaExtractOptions())
	if err != nil {
		t.Fatal(err)
	}
	if infoOn.Tags["Author"] != "Rodrigo" || infoOn.Properties["dimensions"] != "4x3" || infoOn.Properties["custom_plugin_tag"] != "active" {
		t.Fatalf("expected PNG chunk tag, dimensions, and custom enricher when enabled: %+v", infoOn)
	}

	_, _ = host.SetEnabled("exif_meta", false, "")
	_, _ = host.SetEnabled("test_enricher", false, "")
	infoOff, err := meta.ExtractWithOptions("pic.png", pngBytes, reg, host.MetaExtractOptions())
	if err != nil {
		t.Fatal(err)
	}
	if _, hasTag := infoOff.Tags["Author"]; hasTag {
		t.Errorf("expected PNG tEXt chunk omitted when exif_meta disabled, got tags=%+v", infoOff.Tags)
	}
	if infoOff.Properties["dimensions"] != "4x3" {
		t.Errorf("expected dimensions retained when exif_meta disabled, got %+v", infoOff.Properties)
	}
	if _, hasCustom := infoOff.Properties["custom_plugin_tag"]; hasCustom {
		t.Errorf("expected disabled test_enricher skipped, got %+v", infoOff.Properties)
	}
}

func TestBuiltinsConfigValidation(t *testing.T) {
	host := NewDefaultHost()
	if err := host.ValidateConfigs(map[string]plugin.PluginConfig{
		"csv_table":   {Mode: "manual"},
		"secret_mask": {Mode: "auto"},
	}); err != nil {
		t.Fatalf("expected valid transform modes to pass, got %v", err)
	}
	if err := host.ValidateConfigs(map[string]plugin.PluginConfig{
		"csv_table": {Mode: "invalid_mode"},
	}); err == nil {
		t.Fatal("expected invalid transform mode to be rejected")
	}
	if err := host.ValidateConfigs(map[string]plugin.PluginConfig{
		"ocr": {Options: map[string]json.RawMessage{"min_conf": json.RawMessage("0.65")}},
	}); err != nil {
		t.Fatalf("expected valid ocr min_conf=0.65, got %v", err)
	}
	if err := host.ValidateConfigs(map[string]plugin.PluginConfig{
		"ocr": {Options: map[string]json.RawMessage{"min_conf": json.RawMessage("1.5")}},
	}); err == nil {
		t.Fatal("expected out-of-range ocr min_conf=1.5 to fail validation")
	}
}

func TestBuiltinsCatAndInteractiveAcrossFormats(t *testing.T) {
	dir := t.TempDir()
	host := NewDefaultHost()
	reg := all.DefaultRegistry()
	cfg := config.Default()
	cfg.NoColor = true
	env := plugin.InspectEnv{Cfg: cfg, Reg: reg, Host: host}

	newQuitTTY := func() *term.TTY {
		f, err := os.CreateTemp(dir, "tty-*.out")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return term.NewTestTTY(f, term.KeyEvent{Kind: term.KeyRune, Rune: 'q'})
	}

	// 1. Torrent inspector (--cat and interactive)
	torBytes := []byte("d8:announce25:https://tracker.example/a4:infod6:lengthi1024e4:name8:demo.iso12:piece lengthi16384e6:pieces20:01234567890123456789ee")
	torTarget := plugin.Target{Name: "demo.torrent", Head: torBytes, Data: torBytes, Size: int64(len(torBytes))}
	var torCat bytes.Buffer
	if ok, err := host.RenderCat(&torCat, torTarget, env); !ok || err != nil || !strings.Contains(torCat.String(), "demo.iso") {
		t.Fatalf("torrent RenderCat failed: ok=%v err=%v out=%q", ok, err, torCat.String())
	}
	if res, err := host.InspectInteractive(newQuitTTY(), torTarget, env); err != nil || !res.Handled || !res.UsedPager {
		t.Fatalf("torrent InspectInteractive failed: res=%+v err=%v", res, err)
	}

	// 2. PDF inspector (--cat, interactive, and pdf_visual Status + ViewerActions)
	pdfBytes := []byte("%PDF-1.4\n1 0 obj<<>>endobj\ntrailer<<>>\n%%EOF\n")
	pdfPath := filepath.Join(dir, "doc.pdf")
	if err := os.WriteFile(pdfPath, pdfBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	pdfTarget := plugin.Target{Name: pdfPath, DiskPath: pdfPath, Head: pdfBytes, Size: int64(len(pdfBytes)), Regular: true}
	var pdfCat bytes.Buffer
	if ok, err := host.RenderCat(&pdfCat, pdfTarget, env); !ok || err != nil || !strings.Contains(pdfCat.String(), "PDF:") {
		t.Fatalf("pdf RenderCat failed: ok=%v err=%v out=%q", ok, err, pdfCat.String())
	}
	pdfRes, err := host.InspectInteractive(newQuitTTY(), pdfTarget, env)
	if err != nil || !pdfRes.Handled || !pdfRes.UsedPager || pdfRes.DocMeta == nil {
		t.Fatalf("pdf InspectInteractive failed: res=%+v err=%v", pdfRes, err)
	}
	vActs := host.ViewerActions(plugin.ViewerContext{Kind: plugin.ViewerPager, Name: pdfPath, DiskPath: pdfPath, Meta: pdfRes.DocMeta, Host: host, Reg: reg})
	if len(vActs) != 2 || vActs[0].Key != 'v' || vActs[1].Key != 'o' {
		t.Fatalf("expected 'v' (pdf_visual) and 'o' (ocr) ViewerActions, got %+v", vActs)
	}
	// Verify both 'v' and 'o' remain registered and surface actionable hints even when
	// neither poppler/mupdf nor picgrep is installed (e.g. headless ubuntu-slim CI runners).
	t.Run("poppler_free_runner", func(t *testing.T) {
		t.Setenv("PATH", "")
		noToolRes, err := host.InspectInteractive(newQuitTTY(), pdfTarget, env)
		if err != nil || !noToolRes.Handled || noToolRes.DocMeta == nil {
			t.Fatalf("poppler-free pdf InspectInteractive failed: res=%+v err=%v", noToolRes, err)
		}
		acts := host.ViewerActions(plugin.ViewerContext{Kind: plugin.ViewerPager, Name: pdfPath, DiskPath: pdfPath, Meta: noToolRes.DocMeta, Host: host, Reg: reg})
		if len(acts) != 2 || acts[0].Key != 'v' || acts[1].Key != 'o' {
			t.Fatalf("expected 'v' and 'o' actions without poppler/picgrep, got %+v", acts)
		}
		if oc, err := acts[0].Run(newQuitTTY(), cfg, false); err != nil || !strings.Contains(oc.StatusMsg, "pdftoppm") {
			t.Fatalf("expected pdftoppm hint from 'v', got oc=%+v err=%v", oc, err)
		}
		if oc, err := acts[1].Run(newQuitTTY(), cfg, false); err != nil || !strings.Contains(oc.StatusMsg, "picgrep") {
			t.Fatalf("expected picgrep hint from 'o', got oc=%+v err=%v", oc, err)
		}
	})

	// 3. Image inspector (--cat and interactive)
	pngBytes := buildPNGWithTextChunk(t, "Comment", "hi")
	imgPath := filepath.Join(dir, "pic.png")
	if err := os.WriteFile(imgPath, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	imgTarget := plugin.Target{Name: imgPath, DiskPath: imgPath, Head: pngBytes, Size: int64(len(pngBytes)), Regular: true}
	var imgCat bytes.Buffer
	if ok, err := host.RenderCat(&imgCat, imgTarget, env); !ok || err != nil || !strings.Contains(imgCat.String(), "4x3") {
		t.Fatalf("image RenderCat failed: ok=%v err=%v out=%q", ok, err, imgCat.String())
	}
	if res, err := host.InspectInteractive(newQuitTTY(), imgTarget, env); err != nil || !res.Handled || res.BrowseAct != nav.BrowseQuit {
		t.Fatalf("image InspectInteractive failed: res=%+v err=%v", res, err)
	}

	// 3b. HEIC inspector (--cat and interactive fallback when no decoder is installed)
	var heicBuf bytes.Buffer
	// Minimal ftyp box (heic brand) + meta box with ispe (120x80)
	ftypPayload := append([]byte("heic\x00\x00\x00\x00mif1heic"), nil...)
	_ = binary.Write(&heicBuf, binary.BigEndian, uint32(8+len(ftypPayload)))
	heicBuf.WriteString("ftyp")
	heicBuf.Write(ftypPayload)
	// ispe box inside ipco inside iprp inside meta
	var ispe bytes.Buffer
	_ = binary.Write(&ispe, binary.BigEndian, uint32(20))
	ispe.WriteString("ispe")
	ispe.Write([]byte{0, 0, 0, 0})
	_ = binary.Write(&ispe, binary.BigEndian, uint32(120))
	_ = binary.Write(&ispe, binary.BigEndian, uint32(80))
	var ipco bytes.Buffer
	_ = binary.Write(&ipco, binary.BigEndian, uint32(8+ispe.Len()))
	ipco.WriteString("ipco")
	ipco.Write(ispe.Bytes())
	var iprp bytes.Buffer
	_ = binary.Write(&iprp, binary.BigEndian, uint32(8+ipco.Len()))
	iprp.WriteString("iprp")
	iprp.Write(ipco.Bytes())
	_ = binary.Write(&heicBuf, binary.BigEndian, uint32(12+iprp.Len()))
	heicBuf.WriteString("meta")
	heicBuf.Write([]byte{0, 0, 0, 0})
	heicBuf.Write(iprp.Bytes())
	heicBytes := heicBuf.Bytes()
	heicPath := filepath.Join(dir, "photo.heic")
	if err := os.WriteFile(heicPath, heicBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	heicTarget := plugin.Target{Name: heicPath, DiskPath: heicPath, Head: heicBytes, Size: int64(len(heicBytes)), Regular: true}
	var heicCat bytes.Buffer
	if ok, err := host.RenderCat(&heicCat, heicTarget, env); !ok || err != nil || !strings.Contains(heicCat.String(), "120x80") {
		t.Fatalf("heic RenderCat failed: ok=%v err=%v out=%q", ok, err, heicCat.String())
	}
	t.Run("heic_no_decoder_fallback", func(t *testing.T) {
		t.Setenv("PATH", "")
		res, err := host.InspectInteractive(newQuitTTY(), heicTarget, env)
		if err != nil || !res.Handled || !res.UsedPager {
			t.Fatalf("heic InspectInteractive fallback failed: res=%+v err=%v", res, err)
		}
	})

	// 4. Audio FLAC inspector (--cat and interactive)
	var flac bytes.Buffer
	flac.WriteString("fLaC")
	// Minimal STREAMINFO last-metadata-block (header 0x80, len 34)
	flac.Write([]byte{0x80, 0x00, 0x00, 34})
	flac.Write(make([]byte, 34))
	flacBytes := flac.Bytes()
	audTarget := plugin.Target{Name: "song.flac", Head: flacBytes, Data: flacBytes, Size: int64(len(flacBytes))}
	var audCat bytes.Buffer
	if ok, err := host.RenderCat(&audCat, audTarget, env); !ok || err != nil || !strings.Contains(audCat.String(), "FLAC") {
		t.Fatalf("audio RenderCat failed: ok=%v err=%v out=%q", ok, err, audCat.String())
	}
	if res, err := host.InspectInteractive(newQuitTTY(), audTarget, env); err != nil || !res.Handled {
		t.Fatalf("audio InspectInteractive failed: res=%+v err=%v", res, err)
	}

	// 5. EPUB with cover art -> epub_cover ViewerActions & BuildViewerExtraKeys + Archive Pane mode & interactive
	var epubCov bytes.Buffer
	zw := zip.NewWriter(&epubCov)
	mw, _ := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	_, _ = mw.Write([]byte("application/epub+zip"))
	cw, _ := zw.Create("META-INF/container.xml")
	_, _ = cw.Write([]byte(`<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`))
	ow, _ := zw.Create("content.opf")
	_, _ = ow.Write([]byte(`<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="2.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Cov</dc:title><meta name="cover" content="cov"/></metadata><manifest><item id="cov" href="cover.png" media-type="image/png"/><item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c1"/></spine></package>`))
	cvw, _ := zw.Create("cover.png")
	_, _ = cvw.Write(pngBytes)
	chw, _ := zw.Create("ch1.xhtml")
	_, _ = chw.Write([]byte(`<html><body><p>Body</p></body></html>`))
	_ = zw.Close()

	epubBytes := epubCov.Bytes()
	epubTarget := plugin.Target{Name: "book.epub", Head: epubBytes, Data: epubBytes, Size: int64(len(epubBytes))}
	epRes, err := host.InspectInteractive(newQuitTTY(), epubTarget, env)
	if err != nil || !epRes.Handled || !epRes.UsedPager || epRes.DocMeta == nil {
		t.Fatalf("epub InspectInteractive failed: res=%+v err=%v", epRes, err)
	}
	epActs := host.ViewerActions(plugin.ViewerContext{Kind: plugin.ViewerPager, Name: "book.epub", Meta: epRes.DocMeta, Host: host, Reg: reg})
	if len(epActs) != 1 || epActs[0].Key != 'v' {
		t.Fatalf("expected epub_cover 'v' action, got %+v", epActs)
	}
	if _, err := epActs[0].Run(newQuitTTY(), cfg, false); err != nil {
		t.Fatalf("epub_cover Run failed: %v", err)
	}
	eks := buildViewerExtraKeys(host, plugin.ViewerContext{Kind: plugin.ViewerPager, Name: "book.epub", Meta: epRes.DocMeta, Host: host, Reg: reg}, cfg, false)
	if len(eks) != 1 || eks[0].Key != 'v' {
		t.Fatalf("expected 1 ExtraKey from buildViewerExtraKeys, got %+v", eks)
	}
	if _, _, _, err := eks[0].OnPress(newQuitTTY()); err != nil {
		t.Fatalf("ExtraKey OnPress failed: %v", err)
	}

	// Transform plugins auto-apply checks (json_pretty, secret_mask, mermaid, cp437)
	maskCfg := cfg
	maskCfg.MaskSecrets = true
	maskCfg.MaskSecretsSet = true
	envLang := reg.Detect(".env", []byte("API_KEY=secret123"))
	envSpecs := host.TransformsFor(".env", envLang, maskCfg)
	if len(envSpecs) != 1 || !envSpecs[0].AutoApply {
		t.Fatalf("expected secret_mask AutoApply=true, got %+v", envSpecs)
	}
	masked, err := envSpecs[0].Transform([]byte("API_KEY=secret123\n"))
	if err != nil || strings.Contains(string(masked), "secret123") {
		t.Fatalf("expected masked secret output, got %q err=%v", string(masked), err)
	}

	_, _ = host.SetEnabled("epub", false, "")
	paneEnv := env
	paneEnv.Cfg.Pane = config.LineRange{Enabled: true, Start: 1, End: 2}
	var paneZip bytes.Buffer
	if ok, err := host.RenderCat(&paneZip, epubTarget, paneEnv); !ok || err != nil || paneZip.Len() == 0 {
		t.Fatalf("archive Pane RenderCat failed: ok=%v err=%v", ok, err)
	}
	if res, err := host.InspectInteractive(newQuitTTY(), epubTarget, env); err != nil || !res.Handled {
		t.Fatalf("archive InspectInteractive failed: res=%+v err=%v", res, err)
	}
}

func TestOCRPluginCatMetaAndViewerActions(t *testing.T) {
	dir := t.TempDir()
	fakePicgrep := filepath.Join(dir, "picgrep")
	script := `#!/bin/sh
cat <<'EOF'
[{"path":"p.png","blake3":"b","matched_boxes":[],"outputs":{"ocr/rapid":{"ocr_spans":[{"text":"Hello OCR","box":[0.1,0.1,0.4,0.2],"conf":0.95}]}}}]
EOF
`
	if err := os.WriteFile(fakePicgrep, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FILELENS_PICGREP", fakePicgrep)

	host := NewDefaultHost()
	reg := all.DefaultRegistry()
	cfg, err := config.Parse([]string{"--no-color", "--ocr"}, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := host.Sync(nil, cfg); err != nil {
		t.Fatal(err)
	}

	pngBytes := buildPNGWithTextChunk(t, "Comment", "ocr")
	imgPath := filepath.Join(dir, "ocr.png")
	if err := os.WriteFile(imgPath, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. --ocr --cat on image emits plain OCR text
	imgTarget := plugin.Target{Name: imgPath, DiskPath: imgPath, Head: pngBytes, Size: int64(len(pngBytes)), Regular: true}
	var catOut bytes.Buffer
	if ok, err := host.RenderCat(&catOut, imgTarget, plugin.InspectEnv{Cfg: cfg, Reg: reg, Host: host}); !ok || err != nil || strings.TrimSpace(catOut.String()) != "Hello OCR" {
		t.Fatalf("image --ocr RenderCat failed: ok=%v err=%v out=%q", ok, err, catOut.String())
	}

	// 2. -m --ocr enriches metadata via host.MetaExtractOptions() on disk AND in-memory archive entries
	info, err := meta.ExtractWithOptions(imgPath, nil, reg, host.MetaExtractOptions())
	if err != nil || info.Properties["ocr_text"] != "Hello OCR" || info.Properties["ocr_pack"] != "ocr/rapid" {
		t.Fatalf("host.MetaExtractOptions --ocr failed on disk image: info=%+v err=%v", info, err)
	}
	memInfo, err := meta.ExtractWithOptions("nested/archive-entry.png", pngBytes, reg, host.MetaExtractOptions())
	if err != nil || memInfo.Properties["ocr_text"] != "Hello OCR" || memInfo.Properties["ocr_error"] != "" {
		t.Fatalf("host.MetaExtractOptions --ocr failed on in-memory archive entry: info=%+v err=%v", memInfo, err)
	}

	// 2b. -m --ocr on PDFs: skips OCR when native text exists; enriches scanned textless PDFs
	textPDF := buildSimplePDFWithText("Native PDF Text")
	textPDFInfo, err := meta.ExtractWithOptions("native.pdf", textPDF, reg, host.MetaExtractOptions())
	if err != nil || textPDFInfo.Properties["ocr_text"] != "" {
		t.Fatalf("expected native-text PDF not to run OCR, got info=%+v err=%v", textPDFInfo, err)
	}
	if pdfview.VisualTool() != "" {
		scannedPDF := buildSimplePDFWithText("")
		scannedInfo, err := meta.ExtractWithOptions("scanned.pdf", scannedPDF, reg, host.MetaExtractOptions())
		if err != nil || scannedInfo.Properties["ocr_text"] != "Hello OCR" || scannedInfo.Properties["ocr_pages"] != "1/1" {
			t.Fatalf("expected scanned PDF -m --ocr enrichment, got info=%+v err=%v", scannedInfo, err)
		}
		var scannedCat bytes.Buffer
		scannedTarget := plugin.Target{Name: "scanned.pdf", Head: scannedPDF, Data: scannedPDF, Size: int64(len(scannedPDF))}
		if ok, err := host.RenderCat(&scannedCat, scannedTarget, plugin.InspectEnv{Cfg: cfg, Reg: reg, Host: host}); !ok || err != nil || !strings.Contains(scannedCat.String(), "Hello OCR") {
			t.Fatalf("expected scanned PDF --ocr RenderCat via CatOverridePlugin, ok=%v err=%v out=%q", ok, err, scannedCat.String())
		}
		// Disabling 'pdf' must skip PDF OCR enrichment cleanly
		_, _ = host.SetEnabled("pdf", false, "")
		noPDFInfo, err := meta.ExtractWithOptions("scanned.pdf", scannedPDF, reg, host.MetaExtractOptions())
		_, _ = host.SetEnabled("pdf", true, "")
		if err != nil || noPDFInfo.Properties["ocr_text"] != "" {
			t.Fatalf("expected PDF OCR skipped when pdf plugin disabled, got %+v err=%v", noPDFInfo, err)
		}
	}

	// 3. ViewerActions on ViewerImage ('o' pager + 'b' ToggleOverlay)
	fOut, err := os.CreateTemp(dir, "tty-*.out")
	if err != nil {
		t.Fatal(err)
	}
	defer fOut.Close()
	quitTTY := term.NewTestTTY(fOut, term.KeyEvent{Kind: term.KeyRune, Rune: 'q'})

	acts := host.ViewerActions(plugin.ViewerContext{
		Kind:     plugin.ViewerImage,
		Name:     imgPath,
		DiskPath: imgPath,
		Data:     pngBytes,
		Host:     host,
		Reg:      reg,
	})
	if len(acts) != 2 || acts[0].Key != 'o' || acts[1].Key != 'b' {
		t.Fatalf("expected 'o' and 'b' OCR actions on ViewerImage, got %+v", acts)
	}
	if _, err := acts[0].Run(quitTTY, cfg, false); err != nil {
		t.Fatalf("OCR 'o' pager action failed: %v", err)
	}
	ann, badge, msg, err := acts[1].ToggleOverlay(image.NewRGBA(image.Rect(0, 0, 20, 20)))
	if err != nil || ann == nil || badge != "ocr:1" || !strings.Contains(msg, "1 span(s)") {
		t.Fatalf("OCR 'b' ToggleOverlay failed: badge=%q msg=%q err=%v", badge, msg, err)
	}

	// 4. ViewerActions on ViewerPDFVisual exposes both 'o' (page OCR pager) and 'b' (page bounding boxes)
	if pdfview.VisualTool() != "" {
		pdfPath := filepath.Join(dir, "visual.pdf")
		if err := os.WriteFile(pdfPath, buildSimplePDFWithText(""), 0o600); err != nil {
			t.Fatal(err)
		}
		pdfActs := host.ViewerActions(plugin.ViewerContext{
			Kind:       plugin.ViewerPDFVisual,
			Name:       pdfPath,
			DiskPath:   pdfPath,
			PageGetter: func() int { return 1 },
			Host:       host,
			Reg:        reg,
		})
		if len(pdfActs) != 2 || pdfActs[0].Key != 'o' || pdfActs[1].Key != 'b' {
			t.Fatalf("expected 'o' and 'b' OCR actions on ViewerPDFVisual, got %+v", pdfActs)
		}
		pAnn, pBadge, _, err := pdfActs[1].ToggleOverlay(image.NewRGBA(image.Rect(0, 0, 20, 20)))
		if err != nil || pAnn == nil || pBadge != "ocr:1" {
			t.Fatalf("ViewerPDFVisual 'b' ToggleOverlay failed: badge=%q err=%v", pBadge, err)
		}
		quitPDFTTY := term.NewTestTTY(fOut, term.KeyEvent{Kind: term.KeyRune, Rune: 'o'})
		if oc, err := pdfActs[0].Run(quitPDFTTY, cfg, false); err != nil || oc.ExitViewer {
			t.Fatalf("ViewerPDFVisual 'o' pager return failed: oc=%+v err=%v", oc, err)
		}
	}
}
