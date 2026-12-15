package pager

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/fsnotify/fsnotify"
	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/term"
)

// Action tells the caller why the pager exited.
type Action uint8

const (
	ActionQuit Action = iota
	ActionFollowLink
	ActionBack
	ActionForward
	ActionNextFile
	ActionPrevFile
	ActionPrevSibling
	ActionNextSibling
	ActionOpenParentDir
	ActionToggleVisual
)

// Result carries the exit Action and any follow-link target or current scroll position.
type Result struct {
	Action  Action
	Link    lang.Link
	TopLine int
}

type inputMode uint8

const (
	modeNormal inputMode = iota
	modeSearch
	modeFilter
)

// Pager holds the interactive text pager state.
type Pager struct {
	origBuf         *buffer.Buffer
	buf             *buffer.Buffer
	lang            lang.Language
	cfg             config.Config
	theme           lang.Theme
	cache           *lang.Cache
	topLine         int
	horizCol        int
	follow          bool // tail -f mode when parked at bottom (G)
	searchQuery     string
	matchLines      []int // 0-based view line indices matching searchQuery
	filterQuery     string
	filteredIdx     []int // 0-based line indices into buf when filterQuery != ""
	mode            inputMode
	promptBuf       string
	statusMsg       string
	showHelp        bool
	copyOut         io.Writer
	transformed     bool
	visibleLinks    []lang.Link
	visibleLinkRows []int // parallel to visibleLinks: 0-based screen row
	focusedLink     int   // index into visibleLinks, -1 when none
	canBack         bool
	canForward      bool
	multiFile       bool
	allowVisual     bool
	siblingBadge    string
	kindBuf         []lang.TokenKind
}

// Options configures an interactive Pager session.
type Options struct {
	StartLine     int
	CanBack       bool
	CanForward    bool
	MultiFile     bool
	AllowVisual   bool
	SiblingBadge  string
	InitialStatus string
}

// New creates a Pager for buf and language.
func New(buf *buffer.Buffer, language lang.Language, cfg config.Config, opts Options) *Pager {
	p := &Pager{
		origBuf:      buf,
		buf:          buf,
		lang:         language,
		cfg:          cfg,
		theme:        lang.GetTheme(cfg.Theme),
		cache:        lang.NewCache(language),
		topLine:      opts.StartLine,
		focusedLink:  -1,
		canBack:      opts.CanBack,
		canForward:   opts.CanForward,
		multiFile:    opts.MultiFile,
		allowVisual:  opts.AllowVisual,
		siblingBadge: opts.SiblingBadge,
		statusMsg:    opts.InitialStatus,
	}
	// Auto-apply secret masking on .env files (--mask-secrets) and aligned tables on CSV/TSV (default on).
	if tr, ok := language.(lang.Transformer); ok {
		if cfg.MaskSecrets && tr.ToggleKey() == 'S' {
			p.toggleTransform()
		} else if cfg.CSVTable && tr.ToggleKey() == 't' {
			p.toggleTransform()
		}
	}
	return p
}

// RenderFrame renders a single viewport frame of width w and height h into out.
// Exported for deterministic snapshot unit tests.
func (p *Pager) RenderFrame(out io.Writer, w, h int) error {
	if w < 10 {
		w = 80
	}
	if h < 2 {
		h = 24
	}
	bodyH := h - 1
	total := p.viewLineCount()
	p.clampTop(bodyH)

	scr := term.NewScreen(out)
	scr.BeginFrame()
	dst := scr.Buf()

	gutterW := 0
	if p.cfg.LineNumbers {
		digits := numDigits(max(p.buf.LineCount(), 1))
		if digits < 3 {
			digits = 3
		}
		gutterW = digits + 3 // "123 │ "
	}
	textW := w - gutterW
	if textW < 4 {
		textW = 4
	}

	// Collect visible links for Tab / Mouse navigation.
	p.visibleLinks = p.visibleLinks[:0]
	p.visibleLinkRows = p.visibleLinkRows[:0]
	lf, hasLinks := p.lang.(lang.LinkFinder)

	var spans []lang.Span
	var state lang.State
	if p.filterQuery == "" && total > 0 {
		state = p.cache.StateAt(p.topLine, p.buf.Line)
	}

	row := 0
	for viewIdx := p.topLine; row < bodyH; viewIdx++ {
		if viewIdx >= total {
			dst.WriteString(term.ClearEOL)
			if !p.cfg.NoColor {
				dst.WriteString(p.theme.LineNum)
			}
			dst.WriteByte('~')
			if !p.cfg.NoColor {
				dst.WriteString(term.Reset)
			}
			dst.WriteString("\r\n")
			row++
			continue
		}

		realLine := p.realLineIndex(viewIdx)
		raw := p.buf.Line(realLine)
		safe := term.SanitizeESC(term.ExpandTabs(raw, p.cfg.TabSize), p.cfg.RawANSI)
		prevState := state
		spans, state = p.lang.LexLine(safe, state, spans[:0])
		matches := findMatches(safe, p.searchQuery)

		var lineLinks []lang.Link
		if hasLinks && !(p.lang.Name() == "Markdown" && (prevState != 0 || state != 0)) {
			lineLinks = lf.FindLinks(safe, realLine)
		}

		if p.cfg.Wrap {
			chunks := term.WordWrapRanges(string(safe), textW)
			baseRow := row
			for _, l := range lineLinks {
				linkRow := baseRow
				for ci, ch := range chunks {
					if l.Start >= ch.StartByte && l.Start < ch.EndByte {
						linkRow = baseRow + ci
						break
					}
				}
				if linkRow < bodyH {
					p.visibleLinks = append(p.visibleLinks, l)
					p.visibleLinkRows = append(p.visibleLinkRows, linkRow)
				}
			}
			for ci, ch := range chunks {
				if row >= bodyH {
					break
				}
				if p.cfg.LineNumbers {
					if !p.cfg.NoColor {
						dst.WriteString(p.theme.LineNum)
					}
					if ci == 0 {
						fmt.Fprintf(dst, "%*d │ ", gutterW-3, realLine+1)
					} else {
						fmt.Fprintf(dst, "%*s │ ", gutterW-3, "")
					}
					if !p.cfg.NoColor {
						dst.WriteString(term.Reset)
					}
				}
				if p.cfg.RawANSI {
					dst.WriteString(ch.Text)
				} else {
					p.kindBuf = writeHighlightedSlice(dst, safe, ch.StartByte, ch.EndByte, spans, matches, p.theme, p.cfg.NoColor, p.kindBuf)
				}
				if ci == 0 && p.focusedLink >= 0 && p.focusedLink < len(p.visibleLinks) {
					fl := p.visibleLinks[p.focusedLink]
					if fl.Line == realLine && !p.cfg.NoColor {
						dst.WriteString(" \x1b[7m→ ")
						dst.WriteString(fl.Target)
						dst.WriteString("\x1b[0m")
					}
				}
				dst.WriteString(term.ClearEOL)
				dst.WriteString("\r\n")
				row++
			}
			continue
		}

		for _, l := range lineLinks {
			p.visibleLinks = append(p.visibleLinks, l)
			p.visibleLinkRows = append(p.visibleLinkRows, row)
		}

		if p.cfg.LineNumbers {
			if !p.cfg.NoColor {
				dst.WriteString(p.theme.LineNum)
			}
			fmt.Fprintf(dst, "%*d │ ", gutterW-3, realLine+1)
			if !p.cfg.NoColor {
				dst.WriteString(term.Reset)
			}
		}

		// Grapheme- and ANSI-aware horizontal slice preserving full multiline lexer spans.
		vis, _, sByte, eByte := term.SliceColsRange(string(safe), p.horizCol, textW)
		if p.cfg.RawANSI {
			dst.WriteString(vis)
		} else {
			p.kindBuf = writeHighlightedSlice(dst, safe, sByte, eByte, spans, matches, p.theme, p.cfg.NoColor, p.kindBuf)
		}

		// Show focused link indicator if a link on this line is focused.
		if p.focusedLink >= 0 && p.focusedLink < len(p.visibleLinks) {
			fl := p.visibleLinks[p.focusedLink]
			if fl.Line == realLine && !p.cfg.NoColor {
				dst.WriteString(" \x1b[7m→ ")
				dst.WriteString(fl.Target)
				dst.WriteString("\x1b[0m")
			}
		}

		dst.WriteString(term.ClearEOL)
		dst.WriteString("\r\n")
		row++
	}

	if p.focusedLink >= len(p.visibleLinks) {
		p.focusedLink = -1
	}

	// Render status bar on last row.
	p.renderStatusBar(dst, w, bodyH)
	if p.showHelp {
		term.RenderOverlay(dst, w, h, "Pager Help", pagerHelpLines(p), "Press ?, Esc, or q to close", p.cfg.NoColor)
	}
	return scr.EndFrame()
}

func (p *Pager) renderStatusBar(dst *bytes.Buffer, w, bodyH int) {
	if !p.cfg.NoColor {
		dst.WriteString(p.theme.StatusBar)
	}
	var status string
	switch p.mode {
	case modeSearch:
		status = "/" + p.promptBuf + "_"
	case modeFilter:
		status = "filter: " + p.promptBuf + "_"
	default:
		name := filepath.Base(p.buf.Name())
		if p.siblingBadge != "" {
			name = p.siblingBadge + " " + name
		}
		if p.buf.Gzipped() {
			name += " [gz]"
		}
		if p.transformed {
			if tr, ok := p.lang.(lang.Transformer); ok {
				name += " [" + tr.ToggleLabel() + "]"
			}
		}
		if p.filterQuery != "" {
			name += fmt.Sprintf(" [filter:%s (%d)]", p.filterQuery, len(p.filteredIdx))
		}
		if badge := p.searchMatchBadge(); badge != "" {
			name += " " + badge
		}
		if p.cfg.Wrap {
			name += " [wrap]"
		}
		if p.follow {
			name += " [FOLLOW]"
		}
		total := p.viewLineCount()
		posLabel := "All"
		if total > bodyH && total > 0 {
			if p.topLine == 0 {
				posLabel = "Top"
			} else if p.topLine+bodyH >= total {
				posLabel = "Bot"
			} else {
				pct := ((p.topLine + bodyH) * 100) / total
				if pct > 100 {
					pct = 100
				}
				posLabel = fmt.Sprintf("%d%%", pct)
			}
		}
		right := fmt.Sprintf(" %s | %d/%d (%s) ", p.lang.Name(), min(p.topLine+1, max(total, 1)), total, posLabel)
		if p.statusMsg != "" {
			status = " " + p.statusMsg
		} else if p.focusedLink >= 0 && p.focusedLink < len(p.visibleLinks) {
			fl := p.visibleLinks[p.focusedLink]
			if fl.External {
				status = fmt.Sprintf(" url [%d/%d]: %s — Enter/y:copy Esc:cancel", p.focusedLink+1, len(p.visibleLinks), fl.Target)
			} else if p.isNonMarkdownLinkInMarkdown(fl) {
				status = fmt.Sprintf(" link [%d/%d]: %s (non-md) — Enter/y:copy Esc:cancel", p.focusedLink+1, len(p.visibleLinks), fl.Target)
			} else {
				status = fmt.Sprintf(" link [%d/%d]: %s — Enter:open y:copy Esc:cancel", p.focusedLink+1, len(p.visibleLinks), fl.Target)
			}
		} else {
			hints := " ?:help"
			if p.allowVisual {
				hints += " v:visual"
			}
			if len(p.visibleLinks) > 0 {
				hints += " Tab:links"
			}
			if p.cfg.Browse {
				hints += " ◀/▶:sibling Home/u:dir"
			}
			if p.canBack {
				hints += " ^O:back"
			}
			hints += " /:search f:filter q:quit"
			status = " " + name + " │" + hints
		}
		if !p.cfg.NoColor {
			useNerd := term.ResolveIconMode(p.cfg.Icons, false) == "nerd"
			var modePill, rightStyled string
			extraCaps := 0
			if useNerd {
				// Yazi-style rounded Powerline caps (U+E0B6 / U+E0B4)
				modePill = fmt.Sprintf("\x1b[38;5;110;48;5;236m\ue0b6\x1b[1;38;5;232;48;5;110m %s \x1b[0;38;5;110;48;5;236m\ue0b4%s", p.lang.Name(), p.theme.StatusBar)
				rightStyled = fmt.Sprintf("\x1b[38;5;110;48;5;236m\ue0b6\x1b[1;38;5;232;48;5;110m %s \x1b[0;38;5;110;48;5;236m\ue0b4%s %d/%d ", posLabel, p.theme.StatusBar, min(p.topLine+1, max(total, 1)), total)
				extraCaps = 4
			} else {
				modePill = fmt.Sprintf("\x1b[1;38;5;232;48;5;110m %s %s", p.lang.Name(), p.theme.StatusBar)
				rightStyled = fmt.Sprintf("\x1b[1;38;5;232;48;5;110m %s \x1b[0m%s %d/%d ", posLabel, p.theme.StatusBar, min(p.topLine+1, max(total, 1)), total)
			}
			rightPlain := fmt.Sprintf(" %d/%d (%s) ", min(p.topLine+1, max(total, 1)), total, posLabel)
			leftBudget := w - term.DisplayWidth(rightPlain) - term.DisplayWidth(p.lang.Name()) - 3 - extraCaps
			if leftBudget > 4 {
				leftTrim, used := term.SliceCols(status, 0, leftBudget)
				pad := leftBudget - used
				if pad < 0 {
					pad = 0
				}
				dst.WriteString(modePill)
				dst.WriteString(leftTrim)
				dst.WriteString(strings.Repeat(" ", pad))
				dst.WriteString(rightStyled)
				dst.WriteString(term.Reset)
				dst.WriteString(term.ClearEOL)
				return
			}
		}
		leftW := w - term.DisplayWidth(right)
		if leftW < 1 {
			status, _ = term.SliceCols(status, 0, w)
		} else {
			leftTrim, used := term.SliceCols(status, 0, leftW)
			pad := leftW - used
			if pad < 0 {
				pad = 0
			}
			status = leftTrim + strings.Repeat(" ", pad) + right
		}
	}

	finalStatus, used := term.SliceCols(status, 0, w)
	dst.WriteString(finalStatus)
	if used < w {
		dst.WriteString(strings.Repeat(" ", w-used))
	}
	if !p.cfg.NoColor {
		dst.WriteString(term.Reset)
	}
	dst.WriteString(term.ClearEOL)
}

// Run executes the interactive event loop until quit or navigation action.
func (p *Pager) Run(tty *term.TTY) (Result, error) {
	p.copyOut = tty.Out()
	keyCh := tty.Keys()

	// Optional fsnotify live reload watcher for regular files
	reloadCh, closeWatch := startWatcher(p.origBuf.Path())
	defer closeWatch()

	asyncCh := p.origBuf.Updates()

	w, h := tty.Size()
	if err := p.RenderFrame(tty.Out(), w, h); err != nil {
		return Result{}, err
	}

	for {
		select {
		case ev, ok := <-keyCh:
			if !ok {
				return Result{Action: ActionQuit, TopLine: p.topLine}, nil
			}
			res, done := p.handleKey(ev, h-1)
			if done {
				return res, nil
			}
			w, h = tty.Size()
			if err := p.RenderFrame(tty.Out(), w, h); err != nil {
				return Result{}, err
			}

		case <-tty.ResizeCh():
			w, h = tty.Size()
			if err := p.RenderFrame(tty.Out(), w, h); err != nil {
				return Result{}, err
			}

		case <-reloadCh:
			p.reloadFromDisk(h - 1)
			w, h = tty.Size()
			_ = p.RenderFrame(tty.Out(), w, h)

		case <-asyncCh:
			if p.follow {
				p.goBottom(h - 1)
			}
			w, h = tty.Size()
			_ = p.RenderFrame(tty.Out(), w, h)
		}
	}
}

func (p *Pager) handleKey(ev term.KeyEvent, bodyH int) (Result, bool) {
	p.statusMsg = ""

	if p.showHelp {
		switch ev.Kind {
		case term.KeyCtrlC:
			return Result{Action: ActionQuit, TopLine: p.topLine}, true
		default:
			p.showHelp = false
			return Result{}, false
		}
	}

	if p.mode == modeSearch || p.mode == modeFilter {
		switch ev.Kind {
		case term.KeyEsc, term.KeyCtrlC:
			p.mode = modeNormal
			p.promptBuf = ""
		case term.KeyEnter:
			if p.mode == modeSearch {
				p.searchQuery = p.promptBuf
				p.mode = modeNormal
				p.rebuildMatches()
				if p.searchQuery != "" && !p.jumpMatch(1) {
					p.statusMsg = "pattern not found: " + p.searchQuery
				}
			} else {
				p.filterQuery = p.promptBuf
				p.mode = modeNormal
				p.rebuildFilter()
				p.rebuildMatches()
				p.topLine = 0
			}
			p.promptBuf = ""
		case term.KeyBackspace:
			p.promptBuf = term.TrimLastRune(p.promptBuf)
		case term.KeyRune:
			p.promptBuf += string(ev.Rune)
		}
		return Result{}, false
	}

	switch ev.Kind {
	case term.KeyCtrlC:
		return Result{Action: ActionQuit, TopLine: p.topLine}, true
	case term.KeyEsc:
		p.focusedLink = -1
	case term.KeyCtrlO, term.KeyBackspace:
		if p.canBack {
			return Result{Action: ActionBack, TopLine: p.topLine}, true
		}
	case term.KeyUp, term.KeyMouseWheelUp:
		p.focusedLink = -1
		p.follow = false
		p.topLine--
	case term.KeyDown, term.KeyMouseWheelDown:
		p.focusedLink = -1
		p.topLine++
	case term.KeyPgUp, term.KeyCtrlU:
		p.focusedLink = -1
		p.follow = false
		p.topLine -= max(bodyH/2, 1)
	case term.KeyPgDn, term.KeyCtrlD:
		p.focusedLink = -1
		p.topLine += max(bodyH/2, 1)
	case term.KeyHome:
		if p.canBack {
			return Result{Action: ActionBack, TopLine: p.topLine}, true
		}
		if p.cfg.Browse {
			return Result{Action: ActionOpenParentDir, TopLine: p.topLine}, true
		}
		p.focusedLink = -1
		p.follow = false
		p.topLine = 0
	case term.KeyEnd:
		p.focusedLink = -1
		p.goBottom(bodyH)
		p.follow = true
	case term.KeyLeft:
		if p.cfg.Browse && p.horizCol == 0 {
			return Result{Action: ActionPrevSibling, TopLine: p.topLine}, true
		}
		if p.horizCol >= 4 {
			p.horizCol -= 4
		} else {
			p.horizCol = 0
		}
	case term.KeyRight:
		if p.cfg.Browse && p.horizCol == 0 {
			return Result{Action: ActionNextSibling, TopLine: p.topLine}, true
		}
		p.horizCol += 4
	case term.KeyTab:
		if len(p.visibleLinks) > 0 {
			p.focusedLink = (p.focusedLink + 1) % len(p.visibleLinks)
		} else {
			p.statusMsg = "no links visible"
		}
	case term.KeyShiftTab:
		if len(p.visibleLinks) > 0 {
			if p.focusedLink <= 0 {
				p.focusedLink = len(p.visibleLinks) - 1
			} else {
				p.focusedLink--
			}
		}
	case term.KeyEnter:
		if p.focusedLink >= 0 && p.focusedLink < len(p.visibleLinks) {
			return p.activateLink(p.visibleLinks[p.focusedLink])
		}
	case term.KeyMouseClick:
		if link, ok := p.linkAtRow(ev.MouseY); ok {
			return p.activateLink(link)
		}
	case term.KeyRune:
		switch ev.Rune {
		case 'q':
			return Result{Action: ActionQuit, TopLine: p.topLine}, true
		case '?':
			p.showHelp = true
		case 'y':
			if p.focusedLink >= 0 && p.focusedLink < len(p.visibleLinks) {
				target := p.visibleLinks[p.focusedLink].Target
				if p.copyOut != nil {
					_ = term.CopyOSC52(p.copyOut, target)
				}
				p.statusMsg = "copied link: " + target
			} else {
				target := p.origBuf.Path()
				if target == "" {
					target = p.origBuf.Name()
				}
				if p.copyOut != nil {
					_ = term.CopyOSC52(p.copyOut, target)
				}
				p.statusMsg = "copied path: " + filepath.Base(target)
			}
		case 'j':
			p.focusedLink = -1
			p.topLine++
		case 'k':
			p.focusedLink = -1
			p.follow = false
			p.topLine--
		case ' ':
			p.focusedLink = -1
			p.topLine += max(bodyH-1, 1)
		case 'b':
			p.focusedLink = -1
			p.follow = false
			p.topLine -= max(bodyH-1, 1)
		case 'g':
			p.focusedLink = -1
			p.follow = false
			p.topLine = 0
		case 'G':
			p.focusedLink = -1
			p.goBottom(bodyH)
			p.follow = true
		case 'l':
			p.cfg.LineNumbers = !p.cfg.LineNumbers
		case 'w':
			p.cfg.Wrap = !p.cfg.Wrap
		case 'r':
			p.reloadFromDisk(bodyH)
		case '/':
			p.mode = modeSearch
			p.promptBuf = ""
		case 'f':
			p.mode = modeFilter
			p.promptBuf = p.filterQuery
		case 'n':
			if p.searchQuery != "" && !p.jumpMatch(1) {
				p.statusMsg = "pattern not found"
			}
		case 'N':
			if p.searchQuery != "" && !p.jumpMatch(-1) {
				p.statusMsg = "pattern not found"
			}
		case '[':
			if p.canBack {
				return Result{Action: ActionBack, TopLine: p.topLine}, true
			}
		case ']':
			if p.canForward {
				return Result{Action: ActionForward, TopLine: p.topLine}, true
			}
		case '}':
			if p.multiFile {
				return Result{Action: ActionNextFile, TopLine: p.topLine}, true
			}
		case '{':
			if p.multiFile {
				return Result{Action: ActionPrevFile, TopLine: p.topLine}, true
			}
		case 'u':
			if p.cfg.Browse {
				return Result{Action: ActionOpenParentDir, TopLine: p.topLine}, true
			}
		case 'v':
			if p.allowVisual {
				return Result{Action: ActionToggleVisual, TopLine: p.topLine}, true
			}
			if tr, ok := p.lang.(lang.Transformer); ok && tr.ToggleKey() == 'v' {
				p.toggleTransform()
			}
		default:
			if tr, ok := p.lang.(lang.Transformer); ok && ev.Rune == tr.ToggleKey() {
				p.toggleTransform()
			}
		}
	}
	p.clampTop(bodyH)
	return Result{}, false
}

func (p *Pager) activateLink(link lang.Link) (Result, bool) {
	if link.External {
		if p.copyOut != nil {
			_ = term.CopyOSC52(p.copyOut, link.Target)
		}
		p.statusMsg = "copied URL: " + link.Target
		return Result{}, false
	}
	if p.isNonMarkdownLinkInMarkdown(link) {
		if p.copyOut != nil {
			_ = term.CopyOSC52(p.copyOut, link.Target)
		}
		p.statusMsg = "copied non-md link: " + link.Target
		return Result{}, false
	}
	return Result{Action: ActionFollowLink, Link: link, TopLine: p.topLine}, true
}

func (p *Pager) isNonMarkdownLinkInMarkdown(link lang.Link) bool {
	if p.lang.Name() != "Markdown" || link.External {
		return false
	}
	pathPart := link.Target
	if hash := strings.IndexByte(pathPart, '#'); hash >= 0 {
		pathPart = pathPart[:hash]
	}
	if pathPart == "" {
		return false // same-file #anchor
	}
	ext := strings.ToLower(filepath.Ext(pathPart))
	if ext == "" {
		return false // directory candidate; resolved on disk by nav.ResolveLink
	}
	return ext != ".md" && ext != ".markdown" && ext != ".mdx"
}

func (p *Pager) linkAtRow(mouseY int) (lang.Link, bool) {
	for i, r := range p.visibleLinkRows {
		if r == mouseY && i < len(p.visibleLinks) {
			return p.visibleLinks[i], true
		}
	}
	return lang.Link{}, false
}

func (p *Pager) toggleTransform() {
	if p.transformed {
		p.buf = p.origBuf
		p.transformed = false
		p.cache.Reset(p.lang)
		p.rebuildFilter()
		return
	}
	p.applyTransform()
}

func (p *Pager) applyTransform() {
	tr, ok := p.lang.(lang.Transformer)
	if !ok {
		return
	}
	out, err := tr.Transform(p.origBuf.Bytes())
	if err != nil {
		p.statusMsg = "transform error: " + err.Error()
		return
	}
	p.buf = buffer.FromBytes(p.origBuf.Name(), out)
	p.transformed = true
	p.cache.Reset(p.lang)
	p.rebuildFilter()
}

func (p *Pager) viewLineCount() int {
	if p.filterQuery != "" {
		return len(p.filteredIdx)
	}
	return p.buf.LineCount()
}

func (p *Pager) realLineIndex(viewIdx int) int {
	if p.filterQuery != "" {
		if viewIdx >= 0 && viewIdx < len(p.filteredIdx) {
			return p.filteredIdx[viewIdx]
		}
		return 0
	}
	return viewIdx
}

func (p *Pager) rebuildFilter() {
	p.filteredIdx = p.filteredIdx[:0]
	if p.filterQuery == "" {
		return
	}
	n := p.buf.LineCount()
	for i := 0; i < n; i++ {
		if len(findMatches(p.buf.Line(i), p.filterQuery)) > 0 {
			p.filteredIdx = append(p.filteredIdx, i)
		}
	}
}

func (p *Pager) rebuildMatches() {
	p.matchLines = p.matchLines[:0]
	if p.searchQuery == "" {
		return
	}
	total := p.viewLineCount()
	if total > 200_000 {
		total = 200_000
	}
	for i := 0; i < total; i++ {
		if len(findMatches(p.buf.Line(p.realLineIndex(i)), p.searchQuery)) > 0 {
			p.matchLines = append(p.matchLines, i)
		}
	}
}

func (p *Pager) searchMatchBadge() string {
	if p.searchQuery == "" || len(p.matchLines) == 0 {
		return ""
	}
	cur := 0
	for i, ln := range p.matchLines {
		if ln >= p.topLine {
			cur = i + 1
			break
		}
	}
	if cur == 0 {
		cur = len(p.matchLines)
	}
	return fmt.Sprintf("[%d/%d]", cur, len(p.matchLines))
}

func pagerHelpLines(p *Pager) []string {
	lines := []string{
		"j / k, ↑ / ↓     Scroll line down / up",
		"Space / b        Page down / up",
		"g / G            Top / bottom (live follow)",
		"/  n / N         Smartcase search / next / prev",
		"f                Filter visible lines",
		"l / w            Toggle line numbers / word wrap",
		"r                Reload file from disk",
		"y                Copy focused link or file path (OSC 52)",
		"Tab / Shift-Tab  Cycle visible links (Esc clears focus)",
		"Enter            Open local link or copy URL (OSC 52)",
		"Home / Ctrl-O    Back or open parent folder",
	}
	if tr, ok := p.lang.(lang.Transformer); ok {
		lines = append(lines, fmt.Sprintf("%c                Toggle %s", tr.ToggleKey(), tr.ToggleLabel()))
	}
	if p.allowVisual {
		lines = append(lines, "v                Visual page / cover view")
	}
	if p.cfg.Browse {
		lines = append(lines, "← / →  Home / u  Prev/next sibling / parent dir")
	}
	lines = append(lines, "q                Quit")
	return lines
}

func (p *Pager) jumpMatch(dir int) bool {
	total := p.viewLineCount()
	if total == 0 || p.searchQuery == "" {
		return false
	}
	for step := 1; step <= total; step++ {
		idx := (p.topLine + dir*step + total) % total
		if len(findMatches(p.buf.Line(p.realLineIndex(idx)), p.searchQuery)) > 0 {
			p.topLine = idx
			p.follow = false
			return true
		}
	}
	return false
}

func (p *Pager) goBottom(bodyH int) {
	total := p.viewLineCount()
	if total > bodyH {
		p.topLine = total - bodyH
	} else {
		p.topLine = 0
	}
}

func (p *Pager) reloadFromDisk(bodyH int) {
	if p.origBuf.Path() == "" {
		p.statusMsg = "cannot reload in-memory buffer"
		return
	}
	if err := p.origBuf.Reload(); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			p.statusMsg = "file deleted on disk (showing cached copy)"
		} else {
			p.statusMsg = "reload failed: " + err.Error()
		}
		return
	}
	p.cache.Reset(p.lang)
	if p.transformed {
		p.applyTransform()
	}
	if p.filterQuery != "" {
		p.rebuildFilter()
	}
	if p.follow {
		p.goBottom(bodyH)
	} else {
		p.clampTop(bodyH)
	}
	p.statusMsg = "reloaded"
}

func (p *Pager) clampTop(bodyH int) {
	total := p.viewLineCount()
	maxTop := total - bodyH
	if maxTop < 0 {
		maxTop = 0
	}
	if p.topLine < 0 {
		p.topLine = 0
	}
	if p.topLine > maxTop {
		p.topLine = maxTop
	}
}

func startWatcher(path string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	if path == "" {
		return ch, func() {}
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return ch, func() {}
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		_ = watcher.Close()
		return ch, func() {}
	}
	if err := watcher.Add(absPath); err != nil {
		// Try watching parent directory if direct file watch fails
		_ = watcher.Close()
		return ch, func() {}
	}

	done := make(chan struct{})
	go func() {
		defer watcher.Close()
		for {
			select {
			case <-done:
				return
			case ev, ok := <-watcher.Events:
				if !ok {
					return
				}
				if ev.Op&(fsnotify.Write|fsnotify.Create) != 0 {
					select {
					case ch <- struct{}{}:
					default:
					}
					_ = watcher.Add(absPath)
				} else if ev.Op&(fsnotify.Rename|fsnotify.Remove) != 0 {
					// Re-arm on atomic editor replace (vim/etc.), or notify pager if deleted.
					if _, err := os.Stat(absPath); err == nil {
						_ = watcher.Add(absPath)
					}
					select {
					case ch <- struct{}{}:
					default:
					}
				}
			case _, ok := <-watcher.Errors:
				if !ok {
					return
				}
			}
		}
	}()
	return ch, func() { close(done) }
}
