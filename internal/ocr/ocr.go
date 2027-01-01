package ocr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	imageview "github.com/ramayac/filelens/internal/image"
)

const (
	ocrToolTimeout  = 20 * time.Second
	maxOCRJSONBytes = 8 * 1024 * 1024 // 8 MiB safety cap on picgrep JSON stdout
	maxStderrBytes  = 64 * 1024       // 64 KiB cap on diagnostic stderr
)

// emeraldBoxColor matches picgrep's OCR bounding-box highlight RGB(52, 211, 153).
var emeraldBoxColor = color.RGBA{R: 52, G: 211, B: 153, A: 255}

// ErrUnavailable is returned when picgrep is not installed or configured.
var ErrUnavailable = errors.New("OCR requires picgrep on $PATH (https://github.com/sunmodza/picgrep)")

// Box is a normalized [0.0, 1.0] image bounding box [x1, y1, x2, y2] with top-left origin.
type Box [4]float64

// Span represents a single recognized text box returned by picgrep's ONNX OCR runner.
type Span struct {
	Text   string  `json:"text"`
	Box    Box     `json:"box"`
	Conf   float64 `json:"conf"`
	Region string  `json:"region,omitempty"`
}

// Result holds structured OCR spans, reconstructed reading-order lines, and backend metadata.
type Result struct {
	Backend string   `json:"backend"`
	Pack    string   `json:"pack,omitempty"`
	Spans   []Span   `json:"spans"`
	Lines   []string `json:"lines"`
	Text    string   `json:"text"`
}

// toolPath resolves the picgrep executable from customBin (when non-empty) or $PATH.
func toolPath(customBin string) string {
	if custom := strings.TrimSpace(customBin); custom != "" {
		if p, err := exec.LookPath(custom); err == nil {
			return p
		}
		return ""
	}
	p, err := exec.LookPath("picgrep")
	if err != nil {
		return ""
	}
	return p
}

// Available reports whether picgrep is installed and executable.
func Available(customBin string) bool {
	return toolPath(customBin) != ""
}

// limitedBuffer caps captured subprocess output while discarding excess bytes so a noisy
// child process never blocks on an unread OS pipe.
type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	rem := l.limit - l.buf.Len()
	if rem <= 0 {
		l.overflow = true
		return origLen, nil
	}
	if len(p) > rem {
		l.overflow = true
		p = p[:rem]
	}
	_, _ = l.buf.Write(p)
	return origLen, nil
}

// Extract runs picgrep's local ONNX OCR pipeline read-only against imagePath on disk,
// leveraging picgrep's file-stamp SQLite cache on repeat queries.
func Extract(imagePath, customBin string, minConf float64) (*Result, error) {
	bin := toolPath(customBin)
	if bin == "" {
		return nil, ErrUnavailable
	}
	absPath, err := filepath.Abs(imagePath)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), ocrToolTimeout)
	defer cancel()

	var stdoutBuf = limitedBuffer{limit: maxOCRJSONBytes}
	var stderrBuf = limitedBuffer{limit: maxStderrBytes}

	// --no-auto-install guarantees zero unexpected network downloads during inspection.
	cmd := exec.CommandContext(ctx, bin, "--json", "--no-auto-install", "text:/./", absPath) // #nosec G204 -- resolved picgrep binary with fixed flags and absPath
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	waitErr := cmd.Run()

	if stdoutBuf.overflow {
		return nil, errors.New("picgrep JSON output exceeds 8 MiB safety limit")
	}
	if ctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("picgrep OCR timed out after %s", ocrToolTimeout)
	}

	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) && exitErr.ExitCode() == 1 {
			// picgrep exit code 1 means 0 matches (image contains no readable text).
			return &Result{Backend: "picgrep"}, nil
		}
		errMsg := strings.TrimSpace(stderrBuf.buf.String())
		if errMsg == "" {
			errMsg = waitErr.Error()
		}
		return nil, fmt.Errorf("picgrep OCR failed: %s", firstLine(errMsg))
	}

	return parsePicgrepJSON(stdoutBuf.buf.Bytes(), minConf)
}

// ExtractBytes runs picgrep OCR on in-memory image bytes (such as ZIP/ISO archive entries,
// EPUB cover art, or rendered PDF page PNGs) via a short-lived 0600 temporary file.
func ExtractBytes(name string, data []byte, customBin string, minConf float64) (*Result, error) {
	if !Available(customBin) {
		return nil, ErrUnavailable
	}
	tmpDir, err := os.MkdirTemp("", "filelens-ocr-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	ext := extForImage(name, data)
	tmpFile := filepath.Join(tmpDir, "frame"+ext)
	if err := os.WriteFile(tmpFile, data, 0o600); err != nil {
		return nil, err
	}
	return Extract(tmpFile, customBin, minConf)
}

func extForImage(name string, data []byte) string {
	if f, ok := imageview.SniffFormat(data); ok {
		switch f {
		case "PNG":
			return ".png"
		case "JPEG":
			return ".jpg"
		case "GIF":
			return ".gif"
		case "WebP":
			return ".webp"
		}
	}
	if ext := strings.ToLower(filepath.Ext(name)); ext != "" {
		return ext
	}
	return ".png"
}

type picgrepMatchRecord struct {
	MatchedBoxes []picgrepMatchedBox               `json:"matched_boxes"`
	Outputs      map[string]picgrepInferenceOutput `json:"outputs"`
}

type picgrepMatchedBox struct {
	Label     string  `json:"label"`
	PackageID string  `json:"package_id"`
	Box       Box     `json:"box"`
	Conf      float64 `json:"conf"`
}

type picgrepInferenceOutput struct {
	OCRSpans []picgrepOCRSpan `json:"ocr_spans"`
}

type picgrepOCRSpan struct {
	Text string  `json:"text"`
	Box  Box     `json:"box"`
	Conf float64 `json:"conf"`
}

// parsePicgrepJSON decodes `picgrep --json` MatchRecord arrays into structured OCR spans
// and reading-order text lines, filtering spans below minConf.
func parsePicgrepJSON(raw []byte, minConf float64) (*Result, error) {
	trimmed := bytes.TrimSpace(raw)
	res := &Result{Backend: "picgrep"}
	if len(trimmed) == 0 || string(trimmed) == "[]" {
		return res, nil
	}

	var records []picgrepMatchRecord
	if err := json.Unmarshal(trimmed, &records); err != nil {
		return nil, fmt.Errorf("parse picgrep JSON: %w", err)
	}

	addSpan := func(rawText string, box Box, conf float64) {
		txt := strings.TrimSpace(rawText)
		if txt == "" || conf < minConf {
			return
		}
		b := clampBox(box)
		res.Spans = append(res.Spans, Span{
			Text:   txt,
			Box:    b,
			Conf:   conf,
			Region: frameRegion(b),
		})
	}

	// Deterministic pack iteration when multiple outputs exist.
	for _, rec := range records {
		var packIDs []string
		for k, out := range rec.Outputs {
			if len(out.OCRSpans) > 0 {
				packIDs = append(packIDs, k)
			}
		}
		sort.Strings(packIDs)

		if len(packIDs) > 0 {
			if res.Pack == "" {
				res.Pack = packIDs[0]
			}
			for _, pid := range packIDs {
				for _, sp := range rec.Outputs[pid].OCRSpans {
					addSpan(sp.Text, sp.Box, sp.Conf)
				}
			}
			continue
		}

		// Fallback if a custom runner only populated matched_boxes with "text:<value>" labels.
		for _, mb := range rec.MatchedBoxes {
			if res.Pack == "" && mb.PackageID != "" {
				res.Pack = mb.PackageID
			}
			addSpan(strings.TrimPrefix(mb.Label, "text:"), mb.Box, mb.Conf)
		}
	}

	res.Lines = reconstructLines(res.Spans)
	res.Text = strings.Join(res.Lines, "\n")
	return res, nil
}

// frameRegion maps a normalized [0.0, 1.0] box center to picgrep's @region vocabulary
// (@top-left, @top, @top-right, @left, @center, @right, @bottom-left, @bottom, @bottom-right).
func frameRegion(b Box) string {
	cx := (b[0] + b[2]) * 0.5
	cy := (b[1] + b[3]) * 0.5

	v := "center"
	if cy < 1.0/3.0 {
		v = "top"
	} else if cy > 2.0/3.0 {
		v = "bottom"
	}

	h := "center"
	if cx < 1.0/3.0 {
		h = "left"
	} else if cx > 2.0/3.0 {
		h = "right"
	}

	switch {
	case v == "center" && h == "center":
		return "@center"
	case v == "center":
		return "@" + h
	case h == "center":
		return "@" + v
	default:
		return "@" + v + "-" + h
	}
}

// reconstructLines groups 2D OCR bounding boxes into natural top-to-bottom, left-to-right
// reading lines so multi-column UI screenshots and receipts read cleanly in the pager.
func reconstructLines(spans []Span) []string {
	if len(spans) == 0 {
		return nil
	}
	sorted := make([]Span, len(spans))
	copy(sorted, spans)
	sort.SliceStable(sorted, func(i, j int) bool {
		cyI := (sorted[i].Box[1] + sorted[i].Box[3]) * 0.5
		cyJ := (sorted[j].Box[1] + sorted[j].Box[3]) * 0.5
		if math.Abs(cyI-cyJ) > 0.004 {
			return cyI < cyJ
		}
		return sorted[i].Box[0] < sorted[j].Box[0]
	})

	type rowGroup struct {
		centerY float64
		height  float64
		items   []Span
	}
	var groups []rowGroup
	for _, sp := range sorted {
		cy := (sp.Box[1] + sp.Box[3]) * 0.5
		h := max(sp.Box[3]-sp.Box[1], 0.015)
		placed := false
		if len(groups) > 0 {
			last := &groups[len(groups)-1]
			tol := max(last.height, h) * 0.55
			if math.Abs(cy-last.centerY) <= tol {
				n := float64(len(last.items))
				last.centerY = (last.centerY*n + cy) / (n + 1)
				if h > last.height {
					last.height = h
				}
				last.items = append(last.items, sp)
				placed = true
			}
		}
		if !placed {
			groups = append(groups, rowGroup{
				centerY: cy,
				height:  h,
				items:   []Span{sp},
			})
		}
	}

	lines := make([]string, 0, len(groups))
	for _, g := range groups {
		sort.SliceStable(g.items, func(i, j int) bool {
			return g.items[i].Box[0] < g.items[j].Box[0]
		})
		parts := make([]string, 0, len(g.items))
		for _, it := range g.items {
			if it.Text != "" {
				parts = append(parts, it.Text)
			}
		}
		if len(parts) > 0 {
			lines = append(lines, strings.Join(parts, " "))
		}
	}
	return lines
}

// RenderReport formats an OCR Result for interactive pager inspection (reading-order text
// followed by a structured region/confidence span table).
func RenderReport(title string, res *Result) []byte {
	var b bytes.Buffer
	packLabel := "picgrep"
	if res != nil && res.Pack != "" {
		packLabel = "picgrep (" + res.Pack + ")"
	}
	spanCount := 0
	if res != nil {
		spanCount = len(res.Spans)
	}
	fmt.Fprintf(&b, "OCR:    %s — %d span(s) via %s\n\n", title, spanCount, packLabel)
	if res == nil || len(res.Lines) == 0 {
		b.WriteString("(no readable text detected)\n")
		return b.Bytes()
	}

	b.WriteString("── Extracted Text ───────────────────────────────────────\n")
	for _, line := range res.Lines {
		b.WriteString(line)
		b.WriteByte('\n')
	}

	b.WriteString("\n── Detected Spans (picgrep regions & confidence) ────────\n")
	for _, sp := range res.Spans {
		fmt.Fprintf(&b, "  %5.1f%%  %-13s  %s\n", sp.Conf*100.0, sp.Region, sp.Text)
	}
	return b.Bytes()
}

// DrawBoxes clones src into an in-memory *image.RGBA and draws 2px emerald-green
// bounding boxes around spans (matching picgrep's `picgrep -p` Kitty preview style).
func DrawBoxes(src image.Image, spans []Span) *image.RGBA {
	bounds := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), src, bounds.Min, draw.Src)

	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return dst
	}
	for _, sp := range spans {
		bx := clampBox(sp.Box)
		x1 := min(max(int(math.Round(bx[0]*float64(w))), 0), w-1)
		y1 := min(max(int(math.Round(bx[1]*float64(h))), 0), h-1)
		x2 := min(max(int(math.Round(bx[2]*float64(w))), x1), w-1)
		y2 := min(max(int(math.Round(bx[3]*float64(h))), y1), h-1)
		drawRect2px(dst, x1, y1, x2, y2, emeraldBoxColor)
	}
	return dst
}

func drawRect2px(img *image.RGBA, x1, y1, x2, y2 int, col color.RGBA) {
	b := img.Bounds()
	maxX, maxY := b.Dx()-1, b.Dy()-1
	for t := 0; t < 2; t++ {
		ty1 := min(y1+t, maxY)
		ty2 := max(y2-t, 0)
		for x := x1; x <= x2; x++ {
			img.SetRGBA(x, ty1, col)
			img.SetRGBA(x, ty2, col)
		}
		tx1 := min(x1+t, maxX)
		tx2 := max(x2-t, 0)
		for y := y1; y <= y2; y++ {
			img.SetRGBA(tx1, y, col)
			img.SetRGBA(tx2, y, col)
		}
	}
}

func clampBox(b Box) Box {
	for i := range b {
		if math.IsNaN(b[i]) || b[i] < 0 {
			b[i] = 0
		} else if b[i] > 1 {
			b[i] = 1
		}
	}
	if b[2] < b[0] {
		b[0], b[2] = b[2], b[0]
	}
	if b[3] < b[1] {
		b[1], b[3] = b[3], b[1]
	}
	return b
}

func firstLine(s string) string {
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		return s[:idx]
	}
	return s
}
