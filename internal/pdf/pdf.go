package pdfview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ramayac/filelens/internal/config"
	imageview "github.com/ramayac/filelens/internal/image"
	"github.com/ramayac/filelens/internal/lang"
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
	if !Sniff(data) {
		return nil, errors.New("not a PDF file")
	}
	doc = &Document{
		Name: name,
		Tags: make(map[string]string),
	}

	// Parse %PDF-x.y header version
	if nl := bytes.IndexAny(data[:min(len(data), 32)], "\r\n"); nl > 5 {
		doc.Version = strings.TrimSpace(string(data[5:nl]))
	}

	defer func() {
		if r := recover(); r != nil {
			doc.ParseErr = fmt.Sprintf("pure-Go parser could not read this PDF (%v)", r)
			retErr = nil
		}
	}()

	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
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
	if tool := VisualTool(); tool != "" {
		fmt.Fprintf(&b, "Visual: press 'v' to render pages via %s\n", tool)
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
		if tool := VisualTool(); tool != "" {
			fmt.Fprintf(&b, "Press 'v' to view pages visually with %s.\n", tool)
		} else {
			b.WriteString("Install poppler (pdftoppm) or mupdf (mutool) to view pages visually with 'v'.\n")
		}
	} else if !hasText && doc.NumPages > 0 {
		b.WriteString("Note: This PDF appears to be scanned or image-only.\n")
		if VisualTool() == "" {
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

// RenderPagePNG renders a 1-based PDF page to PNG bytes using pdftoppm or mutool.
func RenderPagePNG(pdfPath string, page int) ([]byte, error) {
	tool := VisualTool()
	if tool == "" {
		return nil, errors.New("install pdftoppm (poppler) or mutool (mupdf) for visual PDF mode")
	}
	tmpDir, err := os.MkdirTemp("", "filelens-pdf-*")
	if err != nil {
		return nil, err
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
		return nil, fmt.Errorf("%s failed: %w (%s)", tool, err, strings.TrimSpace(string(out)))
	}
	return os.ReadFile(outPNG)
}

// RunVisual renders PDF pages visually via Kitty Graphics Protocol or TrueColor half-blocks.
func RunVisual(tty *term.TTY, pdfPath string, doc *Document, cfg config.Config) (nav.BrowseAction, error) {
	if doc.NumPages <= 0 {
		return nav.BrowseSwitchToText, nil
	}
	theme := lang.GetTheme(cfg.Theme)
	proto := imageview.DetectProtocol()
	scaleMode := imageview.ModeFit
	curPage := 1
	showHelp := false
	statusMsg := ""

	if proto == imageview.ProtocolKitty && !cfg.NoColor {
		defer func() {
			_, _ = tty.Out().Write([]byte(imageview.KittyClearSeq))
		}()
	}

	render := func() error {
		w, h := tty.Size()
		bodyH := max(h-1, 1)

		pngBytes, err := RenderPagePNG(pdfPath, curPage)
		if err != nil {
			return err
		}
		img, _, err := image.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			return err
		}

		scr := term.NewScreen(tty.Out())
		scr.BeginFrame()
		dst := scr.Buf()
		if proto == imageview.ProtocolKitty && !cfg.NoColor {
			dst.WriteString(imageview.KittyClearSeq)
		}
		dst.WriteString(term.ClearScreen)

		if showHelp {
			for i := 0; i < bodyH; i++ {
				dst.WriteString(term.ClearEOL + "\r\n")
			}
		} else if proto == imageview.ProtocolKitty && !cfg.NoColor {
			if seq, err := imageview.EncodeKittyMode(img, w, bodyH, scaleMode); err == nil {
				dst.WriteString(seq)
			}
			fmt.Fprintf(dst, "\x1b[%d;1H", h)
		} else {
			lines := imageview.RenderHalfBlock(img, w, bodyH)
			for i := 0; i < bodyH; i++ {
				if i < len(lines) {
					dst.WriteString(lines[i])
				}
				dst.WriteString(term.ClearEOL)
				dst.WriteString("\r\n")
			}
		}

		if !cfg.NoColor {
			dst.WriteString(theme.StatusBar)
		}
		hints := "?:help  n/p:page  z:size  y:copy  v:text  q:quit"
		if cfg.Browse {
			hints = "?:help  n/p:page  z:size  y:copy  ◀/▶:sibling  Home/u:dir  v:text  q:quit"
		}
		status := fmt.Sprintf(" %s [Page %d/%d] [%s] │ %s", filepath.Base(pdfPath), curPage, doc.NumPages, scaleMode, hints)
		if statusMsg != "" {
			status = " " + statusMsg
		}
		cut, used := term.SliceCols(status, 0, w)
		dst.WriteString(cut)
		if used < w {
			dst.WriteString(strings.Repeat(" ", w-used))
		}
		if !cfg.NoColor {
			dst.WriteString(term.Reset)
		}
		if showHelp {
			term.RenderOverlay(dst, w, h, "Visual PDF Help", []string{
				"n / p, j / k     Next / previous page",
				"g / G            First / last page",
				"z                Cycle scale mode (fit, wide, orig)",
				"v                Switch back to text view",
				"y                Copy file path (OSC 52)",
				"← / →            Prev / next sibling (Browse Mode)",
				"Home / u         Parent folder (Browse Mode)",
				"q / Esc          Quit",
			}, "Press ?, Esc, or q to close", cfg.NoColor)
		}
		return scr.EndFrame()
	}

	if err := render(); err != nil {
		return nav.BrowseSwitchToText, err
	}

	keyCh := tty.Keys()
	resizeCh := tty.ResizeCh()
	for {
		select {
		case <-resizeCh:
			if err := render(); err != nil {
				return nav.BrowseQuit, err
			}
		case ev, ok := <-keyCh:
			if !ok {
				return nav.BrowseQuit, nil
			}
			statusMsg = ""
			if showHelp {
				if ev.Kind == term.KeyCtrlC {
					return nav.BrowseQuit, nil
				}
				showHelp = false
				if err := render(); err != nil {
					return nav.BrowseQuit, err
				}
				continue
			}
			switch ev.Kind {
			case term.KeyCtrlC, term.KeyEsc:
				return nav.BrowseQuit, nil
			case term.KeyPgDn, term.KeyDown:
				if curPage < doc.NumPages {
					curPage++
				}
			case term.KeyPgUp, term.KeyUp:
				if curPage > 1 {
					curPage--
				}
			case term.KeyLeft:
				if cfg.Browse {
					return nav.BrowsePrevSibling, nil
				}
			case term.KeyRight:
				if cfg.Browse {
					return nav.BrowseNextSibling, nil
				}
			case term.KeyHome:
				if cfg.Browse {
					return nav.BrowseParentDir, nil
				}
				return nav.BrowseQuit, nil
			case term.KeyRune:
				switch ev.Rune {
				case 'q':
					return nav.BrowseQuit, nil
				case '?':
					showHelp = true
				case 'y':
					_ = term.CopyOSC52(tty.Out(), pdfPath)
					statusMsg = "copied path: " + filepath.Base(pdfPath)
				case 'v':
					return nav.BrowseSwitchToText, nil
				case 'z':
					scaleMode = (scaleMode + 1) % 3
				case 'u':
					if cfg.Browse {
						return nav.BrowseParentDir, nil
					}
				case 'n', ' ', 'j':
					if curPage < doc.NumPages {
						curPage++
					}
				case 'p', 'b', 'k':
					if curPage > 1 {
						curPage--
					}
				case 'g':
					curPage = 1
				case 'G':
					curPage = doc.NumPages
				}
			}
			if err := render(); err != nil {
				return nav.BrowseQuit, err
			}
		}
	}
}
