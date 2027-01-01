package pdfview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ramayac/filelens/internal/config"
	imageview "github.com/ramayac/filelens/internal/image"
	"github.com/ramayac/filelens/internal/nav"
	pdf "github.com/ramayac/filelens/internal/pdf/gopdf"
	"github.com/ramayac/filelens/internal/term"
)

const (
	maxPDFTextPages = 500
	pdfToolTimeout  = 10 * time.Second
)

// Document holds extracted PDF metadata and per-page plain text.
type Document struct {
	Name      string
	Version   string
	NumPages  int
	Tags      map[string]string
	Pages     []string
	Truncated bool
	ParseErr  string
}

// Sniff reports whether head starts with the "%PDF-" magic header.
func Sniff(head []byte) bool {
	return len(head) >= 5 && bytes.HasPrefix(head, []byte("%PDF-"))
}

// Parse extracts PDF version, Info dictionary tags, page count, and per-page text in pure Go.
// Recovers safely from malformed or unsupported PDFs without panicking.
func Parse(name string, data []byte) (doc *Document, retErr error) {
	return ParseReaderAt(name, bytes.NewReader(data), int64(len(data)), true)
}

// ParseReaderAt inspects a PDF via io.ReaderAt without reading the full file into memory.
// When extractText is false, only the PDF version, Info tags, and page count are extracted.
func ParseReaderAt(name string, r io.ReaderAt, size int64, extractText bool) (doc *Document, retErr error) {
	var head [32]byte
	n, _ := r.ReadAt(head[:], 0)
	if !Sniff(head[:n]) {
		return nil, errors.New("not a PDF file")
	}
	doc = &Document{
		Name: name,
		Tags: make(map[string]string),
	}

	// Parse %PDF-x.y header version
	if nl := bytes.IndexAny(head[:n], "\r\n"); nl > 5 {
		doc.Version = strings.TrimSpace(string(head[5:nl]))
	}

	defer func() {
		if rec := recover(); rec != nil {
			doc.ParseErr = fmt.Sprintf("pure-Go parser could not read this PDF (%v)", rec)
			retErr = nil
		}
	}()

	reader, err := pdf.NewReader(r, size)
	if err != nil {
		doc.ParseErr = err.Error()
		return doc, nil
	}

	// Extract Info dictionary tags (Title, Author, Subject, Creator, Producer, Keywords)
	info := reader.Trailer().Key("Info")
	if !info.IsNull() {
		for _, key := range []string{"Title", "Author", "Subject", "Creator", "Producer", "Keywords"} {
			v := info.Key(key)
			if !v.IsNull() {
				if s := strings.TrimSpace(v.Text()); s != "" {
					doc.Tags[key] = s
				}
			}
		}
	}

	doc.NumPages = reader.NumPage()
	if !extractText {
		return doc, nil
	}
	limit := doc.NumPages
	if limit > maxPDFTextPages {
		limit = maxPDFTextPages
		doc.Truncated = true
	}

	doc.Pages = make([]string, 0, limit)
	for i := 1; i <= limit; i++ {
		page := reader.Page(i)
		if page.V.IsNull() {
			doc.Pages = append(doc.Pages, "")
			continue
		}
		txt, err := page.GetPlainText(nil)
		if err != nil {
			doc.Pages = append(doc.Pages, "")
			continue
		}
		doc.Pages = append(doc.Pages, strings.TrimSpace(txt))
	}
	return doc, nil
}

// RenderText formats a parsed PDF into readable text pages for the pager and --cat mode.
func RenderText(doc *Document) []byte {
	return RenderTextWithOptions(doc, true)
}

// RenderTextWithOptions formats a parsed PDF into readable text pages, suppressing
// visual helper hints when allowVisual is false (e.g. pdf_visual plugin disabled).
func RenderTextWithOptions(doc *Document, allowVisual bool) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "PDF:    %s", filepath.Base(doc.Name))
	if doc.Version != "" {
		fmt.Fprintf(&b, " (PDF %s)", doc.Version)
	}
	fmt.Fprintf(&b, " — %d page(s)\n", doc.NumPages)
	for _, key := range []string{"Title", "Author", "Subject", "Creator"} {
		if v := doc.Tags[key]; v != "" {
			fmt.Fprintf(&b, "%-7s %s\n", key+":", v)
		}
	}
	if allowVisual {
		if tool := VisualTool(); tool != "" {
			fmt.Fprintf(&b, "Visual: press 'v' to render pages via %s\n", tool)
		}
	}
	b.WriteByte('\n')

	hasText := false
	for i, pageText := range doc.Pages {
		fmt.Fprintf(&b, "── Page %d / %d ─────────────────────────────────────────\n", i+1, doc.NumPages)
		if pageText != "" {
			hasText = true
			b.WriteString(pageText)
			b.WriteByte('\n')
		} else {
			b.WriteString("(no extractable text on this page)\n")
		}
		b.WriteByte('\n')
	}
	if doc.ParseErr != "" && len(doc.Pages) == 0 {
		fmt.Fprintf(&b, "Note: Pure-Go text extraction could not parse this PDF (%s).\n", doc.ParseErr)
		if allowVisual {
			if tool := VisualTool(); tool != "" {
				fmt.Fprintf(&b, "Press 'v' to view pages visually with %s.\n", tool)
			} else {
				b.WriteString("Install poppler (pdftoppm) or mupdf (mutool) to view pages visually with 'v'.\n")
			}
		}
	} else if !hasText && doc.NumPages > 0 {
		b.WriteString("Note: This PDF appears to be scanned or image-only.\n")
		if allowVisual && VisualTool() == "" {
			b.WriteString("Install poppler (pdftoppm) or mupdf (mutool) to render pages visually with 'v'.\n")
		}
	}
	if doc.Truncated {
		fmt.Fprintf(&b, "... truncated after %d of %d pages ...\n", maxPDFTextPages, doc.NumPages)
	}
	return b.Bytes()
}

// EnrichFromPoppler uses `pdfinfo` (when installed) to fill page count and metadata
// for modern PDFs (1.5–2.0 XRef streams) that the pure-Go parser cannot decode.
func EnrichFromPoppler(pdfPath string, doc *Document) {
	if doc == nil || pdfPath == "" {
		return
	}
	if doc.NumPages > 0 && doc.ParseErr == "" {
		return
	}
	pdfinfoBin, err := exec.LookPath("pdfinfo")
	if err != nil {
		if doc.NumPages == 0 && VisualTool() != "" {
			doc.NumPages = 1
		}
		return
	}
	ctxInfo, cancelInfo := context.WithTimeout(context.Background(), pdfToolTimeout)
	defer cancelInfo()
	out, err := exec.CommandContext(ctxInfo, pdfinfoBin, pdfPath).Output() // #nosec G204 -- fixed pdfinfo binary with timeout
	if err != nil {
		if doc.NumPages == 0 && VisualTool() != "" {
			doc.NumPages = 1
		}
		return
	}
	for _, line := range strings.Split(string(out), "\n") {
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:colon])
		v := strings.TrimSpace(line[colon+1:])
		if v == "" {
			continue
		}
		switch k {
		case "Pages":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				doc.NumPages = n
			}
		case "Title", "Author", "Subject", "Creator", "Producer":
			if doc.Tags[k] == "" {
				doc.Tags[k] = v
			}
		}
	}
	if doc.NumPages == 0 && VisualTool() != "" {
		doc.NumPages = 1
	}
	// If pure-Go text extraction failed (e.g. AES-encrypted PDF 1.7), fall back to pdftotext.
	if len(doc.Pages) == 0 && doc.ParseErr != "" {
		if pdftotextBin, err := exec.LookPath("pdftotext"); err == nil {
			ctxTxt, cancelTxt := context.WithTimeout(context.Background(), pdfToolTimeout)
			rawTxt, err := exec.CommandContext(ctxTxt, pdftotextBin, pdfPath, "-").Output() // #nosec G204 -- fixed pdftotext binary with timeout
			cancelTxt()
			if err == nil && len(bytes.TrimSpace(rawTxt)) > 0 {
				rawPages := strings.Split(string(rawTxt), "\f")
				for _, rp := range rawPages {
					trimmed := strings.TrimSpace(rp)
					if trimmed != "" {
						doc.Pages = append(doc.Pages, trimmed)
					}
				}
				if len(doc.Pages) > 0 {
					doc.ParseErr = ""
					if doc.NumPages < len(doc.Pages) {
						doc.NumPages = len(doc.Pages)
					}
				}
			}
		}
	}
}

// VisualTool returns "pdftoppm" or "mutool" if installed on $PATH, or "" otherwise.
func VisualTool() string {
	if _, err := exec.LookPath("pdftoppm"); err == nil {
		return "pdftoppm"
	}
	if _, err := exec.LookPath("mutool"); err == nil {
		return "mutool"
	}
	return ""
}

// WithRenderedPagePNG renders a 1-based PDF page to a temporary PNG file via pdftoppm or mutool,
// invokes fn with the rendered PNG path, and removes the temporary directory before returning.
func WithRenderedPagePNG(pdfPath string, page int, fn func(pngPath string) error) error {
	tool := VisualTool()
	if tool == "" {
		return errors.New("install pdftoppm (poppler) or mutool (mupdf) for visual PDF mode")
	}
	tmpDir, err := os.MkdirTemp("", "filelens-pdf-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	pageStr := strconv.Itoa(page)
	outPNG := filepath.Join(tmpDir, "page.png")

	ctx, cancel := context.WithTimeout(context.Background(), pdfToolTimeout)
	defer cancel()

	var cmd *exec.Cmd
	if tool == "pdftoppm" {
		prefix := filepath.Join(tmpDir, "page")
		cmd = exec.CommandContext(ctx, "pdftoppm", "-png", "-r", "150", "-f", pageStr, "-l", pageStr, "-singlefile", pdfPath, prefix) // #nosec G204 -- fixed pdftoppm binary with timeout
	} else {
		cmd = exec.CommandContext(ctx, "mutool", "draw", "-F", "png", "-r", "150", "-o", outPNG, pdfPath, pageStr) // #nosec G204 -- fixed mutool binary with timeout
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s failed: %w (%s)", tool, err, strings.TrimSpace(string(out)))
	}
	return fn(outPNG)
}

// RenderPagePNG renders a 1-based PDF page to PNG bytes using pdftoppm or mutool.
func RenderPagePNG(pdfPath string, page int) ([]byte, error) {
	var data []byte
	err := WithRenderedPagePNG(pdfPath, page, func(pngPath string) error {
		var rerr error
		data, rerr = os.ReadFile(pngPath) // #nosec G304 -- outPNG inside freshly created 0700 MkdirTemp
		return rerr
	})
	return data, err
}

// RunVisualAtPage renders PDF pages visually starting at *pagePtr (1-based), updating *pagePtr
// as the user navigates so sub-views (like 'o' page OCR) know and preserve the active page.
func RunVisualAtPage(tty *term.TTY, pdfPath string, doc *Document, pagePtr *int, cfg config.Config, multiFile bool, extraKeys []imageview.ExtraKey) (nav.BrowseAction, error) {
	if doc.NumPages <= 0 {
		return nav.BrowseSwitchToText, nil
	}
	curPage := 1
	if pagePtr != nil && *pagePtr >= 1 && *pagePtr <= doc.NumPages {
		curPage = *pagePtr
	}
	syncPage := func(next int) {
		curPage = next
		if pagePtr != nil {
			*pagePtr = curPage
		}
	}
	syncPage(curPage)
	cachedPage := 0
	var cachedImg image.Image
	var cachedKittyB64 string
	isKitty := imageview.DetectProtocol() == imageview.ProtocolKitty && !cfg.NoColor

	helpLines := []string{
		"n / p, j / k     Next / previous page",
		"g / G            First / last page",
		"z                Cycle scale mode (fit, wide, orig)",
		"v                Switch back to text view",
		"y                Copy file path (OSC 52)",
		"← / →            Prev / next sibling (Browse Mode)",
		"Home / u         Parent folder (Browse Mode)",
	}
	var extraHints string
	for _, ek := range extraKeys {
		if ek.HelpLine != "" {
			helpLines = append(helpLines, ek.HelpLine)
		}
		if ek.Hint != "" {
			extraHints += "  " + ek.Hint
		}
	}
	if multiFile {
		helpLines = append(helpLines, "{ / }            Prev / next CLI file")
	}
	helpLines = append(helpLines, "P                Open Plugins & Mods drawer")
	helpLines = append(helpLines, "q / Esc          Quit")

	return imageview.RunViewer(tty, cfg, imageview.ViewerSpec{
		Path:       pdfPath,
		HelpTitle:  "Visual PDF Help",
		HelpLines:  helpLines,
		ExtraKeys:  extraKeys,
		UpIsParent: false,
		MultiFile:  multiFile,
		InitialErr: nav.BrowseSwitchToText,
		PrepareFrame: func() error {
			if cachedPage == curPage && cachedImg != nil {
				return nil
			}
			pngBytes, err := RenderPagePNG(pdfPath, curPage)
			if err != nil {
				return err
			}
			img, _, err := imageview.DecodeSafe(pngBytes)
			if err != nil {
				return err
			}
			cachedPage = curPage
			cachedImg = img
			cachedKittyB64 = ""
			if isKitty {
				cachedKittyB64, _ = imageview.KittyBase64(img, pngBytes)
			}
			return nil
		},
		BaseImage: func() (image.Image, string) {
			return cachedImg, cachedKittyB64
		},
		RenderBody: func(dst *bytes.Buffer, dispImg image.Image, dispB64, overlayBadge string, proto imageview.Protocol, w, h, bodyH int, scaleMode imageview.ScaleMode) string {
			imageview.WriteFrame(dst, dispImg, dispB64, proto, w, h, bodyH, scaleMode, 1.0, cfg.NoColor)
			hints := "?:help  n/p:page  z:size  y:copy" + extraHints + "  v:text  q:quit"
			if cfg.Browse {
				hints = "?:help  n/p:page  z:size  y:copy" + extraHints + "  ◀/▶:sibling  Home/u:dir  v:text  q:quit"
			}
			if multiFile {
				hints = "{/}:file  " + hints
			}
			badge := ""
			if overlayBadge != "" {
				badge = " [" + overlayBadge + "]"
			}
			return fmt.Sprintf(" %s [Page %d/%d] [%s]%s │ %s", filepath.Base(pdfPath), curPage, doc.NumPages, scaleMode, badge, hints)
		},
		OnKey: func(ev term.KeyEvent, _ *imageview.ScaleMode) (nav.BrowseAction, bool) {
			switch ev.Kind {
			case term.KeyPgDn, term.KeyDown:
				if curPage < doc.NumPages {
					syncPage(curPage + 1)
				}
			case term.KeyPgUp, term.KeyUp:
				if curPage > 1 {
					syncPage(curPage - 1)
				}
			case term.KeyRune:
				switch ev.Rune {
				case 'v':
					return nav.BrowseSwitchToText, true
				case 'n', ' ', 'j':
					if curPage < doc.NumPages {
						syncPage(curPage + 1)
					}
				case 'p', 'k':
					if curPage > 1 {
						syncPage(curPage - 1)
					}
				case 'g':
					syncPage(1)
				case 'G':
					syncPage(doc.NumPages)
				}
			}
			return nav.BrowseQuit, false
		},
	})
}
