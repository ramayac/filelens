package term

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/rivo/uniseg"
)

const maxOSC52Bytes = 100 * 1024 // 100 KiB terminal clipboard safety cap

// CopyOSC52 writes an OSC 52 clipboard sequence to w (works in Ghostty, Kitty,
// WezTerm, Konsole, iTerm2, and over SSH without external tools).
func CopyOSC52(w io.Writer, text string) error {
	if w == nil || text == "" {
		return nil
	}
	if len(text) > maxOSC52Bytes {
		text = text[:maxOSC52Bytes]
	}
	b64 := base64.StdEncoding.EncodeToString([]byte(text))
	_, err := fmt.Fprintf(w, "\x1b]52;c;%s\x07", b64)
	return err
}

// FlashStatus paints an immediate transient message on the bottom status row
// before a potentially slow external command (such as picgrep or pdftoppm) runs.
func FlashStatus(tty *TTY, msg, style string, noColor bool) {
	if tty == nil || tty.Out() == nil || msg == "" {
		return
	}
	w, h := tty.Size()
	if h < 1 {
		h = 24
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "\x1b[%d;1H", h)
	WriteBar(&buf, " "+msg, w, style, noColor)
	_, _ = tty.Out().Write(buf.Bytes())
}

// ShortPath replaces the user's home directory prefix with "~" and left-truncates
// with "…" when wider than maxCols so the trailing path segment stays visible.
func ShortPath(p string, maxCols int) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if p == home {
			p = "~"
		} else if strings.HasPrefix(p, home+string(os.PathSeparator)) {
			p = "~" + p[len(home):]
		}
	}
	if maxCols <= 0 || uniseg.StringWidth(p) <= maxCols {
		return p
	}
	if maxCols <= 2 {
		vis, _ := SliceCols(p, 0, maxCols)
		return vis
	}
	// Keep the rightmost (maxCols - 1) columns prefixed by "…".
	var clusters []string
	var widths []int
	gr := uniseg.NewGraphemes(p)
	for gr.Next() {
		clusters = append(clusters, gr.Str())
		widths = append(widths, gr.Width())
	}
	budget := maxCols - 1
	used := 0
	start := len(clusters)
	for i := len(clusters) - 1; i >= 0; i-- {
		if used+widths[i] > budget {
			break
		}
		used += widths[i]
		start = i
	}
	return "…" + strings.Join(clusters[start:], "")
}

// ColorPerm colorizes a Unix permission string (e.g. "drwxr-xr-x") using Yazi-style accents.
func ColorPerm(perm string, noColor bool) string {
	if noColor || perm == "" {
		return perm
	}
	var b strings.Builder
	b.Grow(len(perm) * 12)
	for i := 0; i < len(perm); i++ {
		c := perm[i]
		switch c {
		case 'd':
			b.WriteString("\x1b[38;5;114md")
		case 'l', 'L':
			b.WriteString("\x1b[38;5;81m")
			b.WriteByte(c)
		case 'r':
			b.WriteString("\x1b[38;5;221mr")
		case 'w':
			b.WriteString("\x1b[38;5;203mw")
		case 'x', 's', 'S', 't', 'T':
			b.WriteString("\x1b[38;5;81m")
			b.WriteByte(c)
		case '-':
			b.WriteString("\x1b[38;5;242m-")
		default:
			b.WriteString("\x1b[38;5;245m")
			b.WriteByte(c)
		}
	}
	b.WriteString(Reset)
	return b.String()
}

// HighlightSubstring highlights case-insensitive occurrences of query in text.
func HighlightSubstring(text, query string, noColor bool) string {
	if noColor || query == "" || text == "" {
		return text
	}
	lowText := strings.ToLower(text)
	lowQuery := strings.ToLower(query)
	if !strings.Contains(lowText, lowQuery) {
		return text
	}
	var b strings.Builder
	b.Grow(len(text) + 16)
	pos := 0
	for pos < len(text) {
		idx := strings.Index(lowText[pos:], lowQuery)
		if idx < 0 {
			b.WriteString(text[pos:])
			break
		}
		b.WriteString(text[pos : pos+idx])
		end := pos + idx + len(query)
		if end > len(text) {
			end = len(text)
		}
		b.WriteString("\x1b[1;4;38;5;221m")
		b.WriteString(text[pos+idx : end])
		b.WriteString("\x1b[0m")
		pos = end
	}
	return b.String()
}

// RenderOverlay draws a centered rounded-border modal box on top of the current frame.
func RenderOverlay(dst *bytes.Buffer, w, h int, title string, lines []string, footer string, noColor bool) {
	if w < 12 || h < 5 {
		return
	}
	maxInnerW := min(w-6, 76)
	innerW := uniseg.StringWidth(title) + 4
	if fw := uniseg.StringWidth(footer); fw > innerW {
		innerW = fw
	}
	for _, l := range lines {
		if lw := uniseg.StringWidth(l); lw > innerW {
			innerW = lw
		}
	}
	if innerW > maxInnerW {
		innerW = maxInnerW
	}
	if innerW < 20 {
		innerW = min(20, maxInnerW)
	}

	maxBodyRows := max(h-5, 1)
	visibleLines := lines
	if len(visibleLines) > maxBodyRows {
		visibleLines = visibleLines[:maxBodyRows]
	}

	boxW := innerW + 4 // "│ " + innerW + " │"
	boxH := len(visibleLines) + 3
	if footer != "" {
		boxH++
	}
	startRow := max((h-boxH)/2+1, 1)
	startCol := max((w-boxW)/2+1, 1)

	borderColor := ""
	titleColor := ""
	bodyBg := ""
	footerColor := ""
	reset := ""
	if !noColor {
		borderColor = "\x1b[38;5;110;48;5;235m"
		titleColor = "\x1b[1;38;5;255;48;5;235m"
		bodyBg = "\x1b[38;5;252;48;5;235m"
		footerColor = "\x1b[38;5;245;48;5;235m"
		reset = Reset
	}

	// Top border: ╭─ Title ───────╮
	titleCut, titleW := SliceCols(title, 0, max(innerW-2, 1))
	dashRight := max(boxW-2-titleW-3, 0)
	fmt.Fprintf(dst, "\x1b[%d;%dH%s╭─ %s%s%s %s╮%s",
		startRow, startCol, borderColor, titleColor, titleCut, borderColor,
		strings.Repeat("─", dashRight), reset)

	// Body rows
	for i, l := range visibleLines {
		cut, used := SliceCols(l, 0, innerW)
		pad := ""
		if used < innerW {
			pad = strings.Repeat(" ", innerW-used)
		}
		fmt.Fprintf(dst, "\x1b[%d;%dH%s│ %s%s%s%s │%s",
			startRow+1+i, startCol, borderColor, bodyBg, cut, pad, borderColor, reset)
	}

	// Optional footer row
	row := startRow + 1 + len(visibleLines)
	if footer != "" {
		fCut, fUsed := SliceCols(footer, 0, innerW)
		fPad := ""
		if fUsed < innerW {
			fPad = strings.Repeat(" ", innerW-fUsed)
		}
		fmt.Fprintf(dst, "\x1b[%d;%dH%s│ %s%s%s%s │%s",
			row, startCol, borderColor, footerColor, fCut, fPad, borderColor, reset)
		row++
	}

	// Bottom border: ╰─────────────╯
	fmt.Fprintf(dst, "\x1b[%d;%dH%s╰%s╯%s",
		row, startCol, borderColor, strings.Repeat("─", max(boxW-2, 0)), reset)
}

// ClampScrolloff adjusts a list viewport top index so selected stays visible
// within bodyH rows while keeping at least scrolloff context rows when possible.
func ClampScrolloff(selected, top, total, bodyH, scrolloff int) int {
	if total <= bodyH {
		return 0
	}
	margin := min(scrolloff, max((bodyH-1)/2, 0))
	if selected < top+margin {
		top = max(selected-margin, 0)
	}
	if selected >= top+bodyH-margin {
		top = selected - bodyH + margin + 1
	}
	return max(min(top, max(total-bodyH, 0)), 0)
}

// WriteBar writes a single full-width styled header/footer bar into dst.
func WriteBar(dst *bytes.Buffer, text string, w int, style string, noColor bool) {
	if !noColor {
		dst.WriteString(style)
	}
	cut, used := SliceCols(text, 0, w)
	dst.WriteString(cut)
	if used < w {
		dst.WriteString(strings.Repeat(" ", w-used))
	}
	if !noColor {
		dst.WriteString(Reset)
	}
}

// WriteEmptyBody renders a centered dim message across bodyH terminal rows.
func WriteEmptyBody(dst *bytes.Buffer, msg string, w, bodyH int, noColor bool) {
	for row := 0; row < bodyH; row++ {
		if row == bodyH/2 {
			if !noColor {
				dst.WriteString("\x1b[38;5;244m")
			}
			cut, _ := SliceCols(msg, 0, w)
			dst.WriteString(cut)
			if !noColor {
				dst.WriteString(Reset)
			}
		}
		dst.WriteString(ClearEOL + "\r\n")
	}
}

// ListState manages cursor position, viewport scrolloff, live '/' filtering, and modal state
// shared across interactive list views (directory browser and archive inspector).
type ListState struct {
	Selected  int
	Top       int
	Filter    string
	Filtering bool
	ShowHelp  bool
	StatusMsg string
}

// Clamp bounds Selected to [0, total-1] and updates Top with a 4-row scrolloff margin.
func (ls *ListState) Clamp(total, bodyH int) {
	if ls.Selected >= total {
		ls.Selected = max(total-1, 0)
	}
	if ls.Selected < 0 {
		ls.Selected = 0
	}
	ls.Top = ClampScrolloff(ls.Selected, ls.Top, total, bodyH, 4)
}

// WriteRow renders one list item row with "> " cursor highlight and full-width reverse video when selected.
func (ls *ListState) WriteRow(dst *bytes.Buffer, w, idx int, plainBody, colorBody string, noColor bool) {
	selected := idx == ls.Selected
	marker := "  "
	if selected {
		marker = "> "
		if !noColor {
			dst.WriteString(ReverseOn)
		}
	}
	body := colorBody
	if noColor || selected {
		body = plainBody
	}
	cut, u := SliceCols(marker+body, 0, w)
	dst.WriteString(cut)
	if selected && u < w {
		dst.WriteString(strings.Repeat(" ", w-u))
	}
	if selected && !noColor {
		dst.WriteString(Reset)
	}
	dst.WriteString(ClearEOL + "\r\n")
}

// HandleFilterKey processes a key event while Filtering is active.
// Returns filterChanged=true when the caller should recompute its filtered slice.
func (ls *ListState) HandleFilterKey(ev KeyEvent) (filterChanged bool) {
	switch ev.Kind {
	case KeyEsc, KeyCtrlC, KeyEnter:
		ls.Filtering = false
	case KeyBackspace:
		ls.Filter = TrimLastRune(ls.Filter)
		ls.Selected, ls.Top = 0, 0
		return true
	case KeyRune:
		ls.Filter += string(ev.Rune)
		ls.Selected, ls.Top = 0, 0
		return true
	}
	return false
}

// HandleNavKey handles common list cursor movement, '/' filter activation, and '?' help toggle.
func (ls *ListState) HandleNavKey(ev KeyEvent, total int) bool {
	switch ev.Kind {
	case KeyUp, KeyMouseWheelUp:
		if ls.Selected > 0 {
			ls.Selected--
		}
		return true
	case KeyDown, KeyMouseWheelDown:
		if ls.Selected < total-1 {
			ls.Selected++
		}
		return true
	case KeyPgUp:
		ls.Selected = max(ls.Selected-10, 0)
		return true
	case KeyPgDn:
		ls.Selected = min(ls.Selected+10, max(total-1, 0))
		return true
	case KeyEnd:
		ls.Selected = max(total-1, 0)
		return true
	case KeyRune:
		switch ev.Rune {
		case '?':
			ls.ShowHelp = true
			return true
		case 'j':
			if ls.Selected < total-1 {
				ls.Selected++
			}
			return true
		case 'k':
			if ls.Selected > 0 {
				ls.Selected--
			}
			return true
		case 'g':
			ls.Selected = 0
			return true
		case 'G':
			ls.Selected = max(total-1, 0)
			return true
		case '/':
			ls.Filtering = true
			return true
		}
	}
	return false
}
