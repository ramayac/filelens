package pdfview

import (
	"bytes"
	"fmt"
	"image"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/nav"
	"github.com/ramayac/filelens/internal/term"
)

// buildMinimalPDF builds a valid 1-page PDF 1.4 document with Info metadata and plain text.
func buildMinimalPDF(title, author, text string) []byte {
	var buf bytes.Buffer
	var offsets []int

	buf.WriteString("%PDF-1.4\n")
	writeObj := func(num int, body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}

	stream := fmt.Sprintf("BT /F1 12 Tf 72 720 Td (%s) Tj ET", text)
	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	writeObj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>")
	writeObj(4, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	writeObj(5, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	writeObj(6, fmt.Sprintf("<< /Title (%s) /Author (%s) >>", title, author))

	xrefPos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R /Info 6 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefPos)
	return buf.Bytes()
}

func TestSniffParseAndRenderPDF(t *testing.T) {
	raw := buildMinimalPDF("FileLens Manual", "Rodrigo", "Hello from FileLens PDF!")
	if !Sniff(raw) {
		t.Fatal("expected Sniff=true")
	}
	if Sniff([]byte("not a pdf")) {
		t.Fatal("expected Sniff=false for plain text")
	}

	doc, err := Parse("manual.pdf", raw)
	if err != nil {
		t.Fatalf("Parse PDF: %v", err)
	}
	if doc.Version != "1.4" || doc.NumPages != 1 {
		t.Errorf("unexpected PDF header/pages: version=%q pages=%d", doc.Version, doc.NumPages)
	}
	if doc.Tags["Title"] != "FileLens Manual" || doc.Tags["Author"] != "Rodrigo" {
		t.Errorf("unexpected PDF tags: %+v", doc.Tags)
	}
	rendered := string(RenderTextWithOptions(doc, true))
	if !strings.Contains(rendered, "Hello from FileLens PDF!") || !strings.Contains(rendered, "Page 1 / 1") {
		t.Errorf("unexpected rendered PDF text:\n%s", rendered)
	}
}

func TestRenderPagePNGWithVisualTool(t *testing.T) {
	if VisualTool() == "" {
		t.Skip("pdftoppm/mutool not installed")
	}
	pdfPath := filepath.Join(t.TempDir(), "sample.pdf")
	if err := os.WriteFile(pdfPath, buildMinimalPDF("Visual Test", "Rodrigo", "Hello Visual PDF!"), 0o600); err != nil {
		t.Fatal(err)
	}
	pngBytes, err := RenderPagePNG(pdfPath, 1)
	if err != nil {
		t.Fatalf("RenderPagePNG failed: %v", err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(pngBytes))
	if err != nil || format != "png" || cfg.Width <= 0 || cfg.Height <= 0 {
		t.Fatalf("expected valid PNG image, got format=%q %dx%d err=%v", format, cfg.Width, cfg.Height, err)
	}
}

func TestParseFallbackOnUnsupportedPDF(t *testing.T) {
	// A PDF 1.7 header with a body dslipak/pdf cannot parse should still return a usable Document
	// (never drop to [hex] or disable visual mode).
	raw := []byte("%PDF-1.7\n1 0 obj\n<< /Type /XRef >>\nendobj\n%%EOF\n")
	doc, err := Parse("modern.pdf", raw)
	if err != nil {
		t.Fatalf("expected graceful fallback Document without hard error, got err=%v", err)
	}
	if doc == nil || doc.Version != "1.7" {
		t.Fatalf("expected Version 1.7 fallback doc, got %+v", doc)
	}
}

func TestParseCorruptFlateStreamDoesNotHang(t *testing.T) {
	// A FlateDecode content stream with invalid zlib data triggers an error in
	// strm.Reader(), which caused dslipak/pdf's buffer.reload() to loop forever.
	var buf bytes.Buffer
	var offsets []int
	buf.WriteString("%PDF-1.4\n")
	writeObj := func(num int, body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	badStream := "\x78\x9c\x01\x05\x00\xfa\xffhel" // valid zlib header, truncated deflate block
	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	writeObj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R >>")
	writeObj(4, fmt.Sprintf("<< /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream", len(badStream), badStream))
	xrefPos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefPos)

	done := make(chan struct{})
	go func() {
		defer close(done)
		doc, err := Parse("corrupt-flate.pdf", buf.Bytes())
		if err != nil {
			t.Errorf("expected graceful parse, got err=%v", err)
		}
		if doc == nil || doc.NumPages != 1 {
			t.Errorf("expected 1 page, got %+v", doc)
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Parse hung on corrupt FlateDecode stream")
	}
}

func TestEnrichFromPoppler(t *testing.T) {
	if VisualTool() == "" {
		t.Skip("pdfinfo/pdftoppm not installed")
	}
	pdfPath := filepath.Join(t.TempDir(), "enrich.pdf")
	if err := os.WriteFile(pdfPath, buildMinimalPDF("Enrich Title", "Enrich Author", "Enriched Poppler Text"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := &Document{
		Name:     pdfPath,
		Tags:     make(map[string]string),
		ParseErr: "simulated pure-Go failure",
	}
	EnrichFromPoppler(pdfPath, doc)
	if doc.NumPages < 1 {
		t.Errorf("expected NumPages >= 1 after EnrichFromPoppler, got %d", doc.NumPages)
	}
}

func TestRunVisualAtPageKeysAndNavigation(t *testing.T) {
	cfg := config.Default()
	cfg.NoColor = true

	// 0-page document returns BrowseSwitchToText immediately without rendering.
	outFile, err := os.Create(filepath.Join(t.TempDir(), "tty0.out"))
	if err != nil {
		t.Fatal(err)
	}
	defer outFile.Close()
	emptyAct, err := RunVisualAtPage(term.NewTestTTY(outFile), "empty.pdf", &Document{NumPages: 0}, nil, cfg, false, nil)
	if err != nil || emptyAct != nav.BrowseSwitchToText {
		t.Fatalf("expected BrowseSwitchToText for 0-page doc, got act=%v err=%v", emptyAct, err)
	}

	if VisualTool() == "" {
		t.Skip("pdftoppm/mutool not installed")
	}

	// Build a 2-page PDF and exercise n, p, G, g, z, ?, Esc, and v keys.
	dir := t.TempDir()
	pdfPath := filepath.Join(dir, "two.pdf")
	twoPage := "%PDF-1.4\n" +
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n" +
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>\nendobj\n" +
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>\nendobj\n" +
		"4 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>\nendobj\n" +
		"trailer\n<< /Root 1 0 R >>\n%%EOF\n"
	if err := os.WriteFile(pdfPath, []byte(twoPage), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := &Document{Name: pdfPath, NumPages: 2}
	curPage := 1
	out2, err := os.Create(filepath.Join(dir, "tty2.out"))
	if err != nil {
		t.Fatal(err)
	}
	defer out2.Close()

	tty := term.NewTestTTY(out2,
		term.KeyEvent{Kind: term.KeyRune, Rune: 'n'}, // page 2
		term.KeyEvent{Kind: term.KeyRune, Rune: 'p'}, // page 1
		term.KeyEvent{Kind: term.KeyRune, Rune: 'G'}, // page 2
		term.KeyEvent{Kind: term.KeyRune, Rune: 'g'}, // page 1
		term.KeyEvent{Kind: term.KeyPgDn},            // page 2
		term.KeyEvent{Kind: term.KeyRune, Rune: 'z'}, // scale wide
		term.KeyEvent{Kind: term.KeyRune, Rune: '?'}, // open help
		term.KeyEvent{Kind: term.KeyEsc},             // close help
		term.KeyEvent{Kind: term.KeyRune, Rune: 'v'}, // switch back to text
	)
	act, err := RunVisualAtPage(tty, pdfPath, doc, &curPage, cfg, true, nil)
	if err != nil || act != nav.BrowseSwitchToText {
		t.Fatalf("RunVisualAtPage failed: act=%v err=%v", act, err)
	}
	if curPage != 2 {
		t.Errorf("expected curPage=2 after PgDn, got %d", curPage)
	}
}

func FuzzParse(f *testing.F) {
	f.Add(buildMinimalPDF("Title", "Author", "Hello"))
	f.Add([]byte("%PDF-1.7\n1 0 obj\n<< /Type /XRef >>\nendobj\n%%EOF\n"))
	f.Add([]byte("not a pdf"))
	f.Fuzz(func(t *testing.T, data []byte) {
		doc, err := Parse("fuzz.pdf", data)
		if err == nil && doc != nil {
			_ = RenderTextWithOptions(doc, false)
		}
	})
}
