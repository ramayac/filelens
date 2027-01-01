package pager

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fsnotify/fsnotify"
	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/guard"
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
	ActionOpenPlugins
	ActionPluginKey
)

// Result carries the exit Action and any follow-link target, plugin key, or current scroll position.
type Result struct {
	Action    Action
	Link      lang.Link
	PluginKey rune
	TopLine   int
}

// TransformSpec defines a key-toggled buffer transformation contributed by an enabled plugin.
type TransformSpec struct {
	Key       rune
	Label     string
	AutoApply bool
	Transform func(src []byte) ([]byte, error)
}

// ExtraAction defines an extra keybinding contributed to the pager by an enabled plugin.
type ExtraAction struct {
	Key      rune
	Hint     string
	HelpLine string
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
	transforms      []TransformSpec
	activeTransform int // index into transforms, -1 when none
	extraActions    []ExtraAction
	visibleLinks    []lang.Link
	visibleLinkRows []int // parallel to visibleLinks: 0-based screen row
	focusedLink     int   // index into visibleLinks, -1 when none
	canBack         bool
	canForward      bool
	multiFile       bool
	allowVisual     bool
	siblingBadge    string
	fileBadge       string
	kindBuf         []lang.TokenKind
	scr             term.Screen
}

// Options configures an interactive Pager session.
type Options struct {
	StartLine            int
	CanBack              bool
	CanForward           bool
	MultiFile            bool
	AllowVisual          bool
	TransformsConfigured bool
	Transforms           []TransformSpec
	ExtraActions         []ExtraAction
	SiblingBadge         string
	FileBadge            string
	InitialStatus        string
}

// ShouldAutoTransform reports whether tr should be applied automatically on file open
// under cfg (--mask-secrets -> 'S', --csv-table -> 't').
func ShouldAutoTransform(cfg config.Config, tr lang.Transformer) bool {
	return (cfg.MaskSecrets && tr.ToggleKey() == 'S') || (cfg.CSVTable && tr.ToggleKey() == 't')
}

// ApplyAutoTransform applies any configured automatic transformer when buf is within
// guard.MaxTransformBytes (16 MiB), returning the transformed buffer and true if applied.
func ApplyAutoTransform(buf *buffer.Buffer, language lang.Language, cfg config.Config) (*buffer.Buffer, bool) {
	tr, ok := language.(lang.Transformer)
	if !ok || !ShouldAutoTransform(cfg, tr) || buf.Size() > guard.MaxTransformBytes {
		return buf, false
	}
	out, err := tr.Transform(buf.Bytes())
	if err != nil {
		return buf, false
	}
	return buffer.FromBytes(buf.Name(), out), true
}

// ApplyTransformSpecs applies the first auto-enabled TransformSpec when buf fits within
// guard.MaxTransformBytes (16 MiB), returning the transformed buffer and active index (-1 if none).
func ApplyTransformSpecs(buf *buffer.Buffer, specs []TransformSpec) (*buffer.Buffer, int) {
	if buf.Size() > guard.MaxTransformBytes {
		return buf, -1
	}
	for i, sp := range specs {
		if !sp.AutoApply || sp.Transform == nil {
			continue
		}
		out, err := sp.Transform(buf.Bytes())
		if err != nil {
			continue
		}
		return buffer.FromBytes(buf.Name(), out), i
	}
	return buf, -1
}

func defaultTransformsForLang(language lang.Language, cfg config.Config) []TransformSpec {
	tr, ok := language.(lang.Transformer)
	if !ok {
		return nil
	}
	return []TransformSpec{{
		Key:       tr.ToggleKey(),
		Label:     tr.ToggleLabel(),
		AutoApply: ShouldAutoTransform(cfg, tr),
		Transform: tr.Transform,
	}}
}

// New creates a Pager for buf and language.
func New(buf *buffer.Buffer, language lang.Language, cfg config.Config, opts Options) *Pager {
	specs := opts.Transforms
	if !opts.TransformsConfigured {
		specs = defaultTransformsForLang(language, cfg)
	}
	viewBuf, activeIdx := ApplyTransformSpecs(buf, specs)
	return &Pager{
		origBuf:         buf,
		buf:             viewBuf,
		lang:            language,
		cfg:             cfg,
		theme:           lang.GetTheme(cfg.Theme),
		cache:           lang.NewCache(language),
		topLine:         opts.StartLine,
		focusedLink:     -1,
		transformed:     activeIdx >= 0,
		transforms:      specs,
		activeTransform: activeIdx,
		extraActions:    opts.ExtraActions,
		canBack:         opts.CanBack,
		canForward:      opts.CanForward,
		multiFile:       opts.MultiFile,
		allowVisual:     opts.AllowVisual,
		siblingBadge:    opts.SiblingBadge,
		fileBadge:       opts.FileBadge,
		statusMsg:       opts.InitialStatus,
	}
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

	p.scr.SetOutput(out)
	p.scr.BeginFrame()
	dst := p.scr.Buf()

	digits := 0
	gutterW := 0
	if p.cfg.LineNumbers {
		digits = max(numDigits(max(p.buf.LineCount(), 1)), 3)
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
		if p.filterQuery != "" {
			state = p.cache.StateAt(realLine, p.buf.Line)
		}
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
					writeGutter(dst, realLine+1, digits, ci > 0, p.theme, p.cfg.NoColor)
				}
				if p.cfg.RawANSI {
					dst.WriteString(ch.Text)
				} else {
					p.kindBuf = writeHighlightedSlice(dst, safe, ch.StartByte, ch.EndByte, spans, matches, p.theme, p.cfg.NoColor, p.kindBuf)
				}
				if ci == 0 {
					p.writeFocusedLinkBadge(dst, realLine)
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
			writeGutter(dst, realLine+1, digits, false, p.theme, p.cfg.NoColor)
		}

		// Grapheme- and ANSI-aware horizontal slice preserving full multiline lexer spans.
		vis, _, sByte, eByte := term.SliceBytesColsRange(safe, p.horizCol, textW)
		if p.cfg.RawANSI {
			dst.Write(vis)
		} else {
			p.kindBuf = writeHighlightedSlice(dst, safe, sByte, eByte, spans, matches, p.theme, p.cfg.NoColor, p.kindBuf)
		}

		p.writeFocusedLinkBadge(dst, realLine)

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
	return p.scr.EndFrame()
}

func (p *Pager) writeFocusedLinkBadge(dst *bytes.Buffer, realLine int) {
	if p.focusedLink >= 0 && p.focusedLink < len(p.visibleLinks) && !p.cfg.NoColor {
		fl := p.visibleLinks[p.focusedLink]
		if fl.Line == realLine {
			dst.WriteString(" \x1b[7m→ ")
			dst.WriteString(fl.Target)
			dst.WriteString("\x1b[0m")
		}
	}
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
		if p.fileBadge != "" {
			name = p.fileBadge + " " + name
		}
		if p.siblingBadge != "" {
			name = p.siblingBadge + " " + name
		}
		if p.horizCol > 0 && !p.cfg.Wrap {
			name += fmt.Sprintf(" [col+%d]", p.horizCol)
		}
		if p.buf.Gzipped() {
			name += " [gz]"
		}
		if p.activeTransform >= 0 && p.activeTransform < len(p.transforms) {
			if lbl := p.transforms[p.activeTransform].Label; lbl != "" {
				name += " [" + lbl + "]"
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
				posLabel = fmt.Sprintf("%d%%", min(((p.topLine+bodyH)*100)/total, 100))
			}
		}
		right := fmt.Sprintf(" %s | %d/%d (%s) ", p.lang.Name(), min(p.topLine+1, max(total, 1)), total, posLabel)
		if p.statusMsg != "" {
			status = " " + p.statusMsg
		} else if streamErr := p.origBuf.Err(); streamErr != nil {
			status = " stream error: " + streamErr.Error()
		} else if p.focusedLink >= 0 && p.focusedLink < len(p.visibleLinks) {
			fl := p.visibleLinks[p.focusedLink]
			lbl := ""
			if fl.Label != "" && fl.Label != fl.Target {
				lbl = " (" + fl.Label + ")"
			}
			if fl.External {
				status = fmt.Sprintf(" url [%d/%d]: %s%s — Enter/y:copy Esc:cancel", p.focusedLink+1, len(p.visibleLinks), fl.Target, lbl)
			} else {
				status = fmt.Sprintf(" link [%d/%d]: %s%s — Enter:open y:copy Esc:cancel", p.focusedLink+1, len(p.visibleLinks), fl.Target, lbl)
			}
		} else {
			hints := " ?:help"
			if p.allowVisual {
				hints += " v:visual"
			}
			for _, ea := range p.extraActions {
				if ea.Hint != "" && !(p.allowVisual && ea.Key == 'v') {
					hints += " " + ea.Hint
				}
			}
			if len(p.visibleLinks) > 0 {
				hints += " Tab:links"
			}
			if p.multiFile {
				hints += " {/}:file"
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
				dst.WriteString(modePill)
				dst.WriteString(leftTrim)
				dst.WriteString(strings.Repeat(" ", max(leftBudget-used, 0)))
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
			status = leftTrim + strings.Repeat(" ", max(leftW-used, 0)) + right
		}
	}

	term.WriteBar(dst, status, w, "", p.cfg.NoColor)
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
		if ev.Kind == term.KeyCtrlC {
			return Result{Action: ActionQuit, TopLine: p.topLine}, true
		}
		p.showHelp = false
		return Result{}, false
	}

	if p.mode == modeSearch || p.mode == modeFilter {
		switch ev.Kind {
		case term.KeyEsc, term.KeyCtrlC:
			p.mode = modeNormal
			p.promptBuf = ""
		case term.KeyEnter:
			p.focusedLink = -1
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
		if p.focusedLink >= 0 {
			p.focusedLink = -1
		} else if p.filterQuery != "" {
			p.filterQuery = ""
			p.rebuildFilter()
			p.rebuildMatches()
			p.statusMsg = "filter cleared"
		} else if p.searchQuery != "" {
			p.searchQuery = ""
			p.matchLines = p.matchLines[:0]
			p.statusMsg = "search cleared"
		}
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
		p.focusedLink = -1
		p.horizCol = max(p.horizCol-4, 0)
	case term.KeyRight:
		if p.cfg.Browse && p.horizCol == 0 {
			return Result{Action: ActionNextSibling, TopLine: p.topLine}, true
		}
		p.focusedLink = -1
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
		} else {
			p.statusMsg = "no links visible"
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
				p.copyClipboard(target, "copied link: "+target)
			} else {
				target := p.origBuf.Path()
				if target == "" {
					target = p.origBuf.Name()
				}
				p.copyClipboard(target, "copied path: "+filepath.Base(target))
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
			p.focusedLink = -1
			p.cfg.LineNumbers = !p.cfg.LineNumbers
		case 'w':
			p.focusedLink = -1
			p.cfg.Wrap = !p.cfg.Wrap
			if p.cfg.Wrap {
				p.horizCol = 0
			}
		case 'H':
			p.focusedLink = -1
			p.horizCol = max(p.horizCol-8, 0)
		case 'L':
			if !p.cfg.Wrap {
				p.focusedLink = -1
				p.horizCol += 8
			}
		case 'r':
			p.focusedLink = -1
			p.reloadFromDisk(bodyH)
		case '/':
			p.mode = modeSearch
			p.promptBuf = ""
		case 'f':
			p.mode = modeFilter
			p.promptBuf = p.filterQuery
		case 'n':
			p.focusedLink = -1
			if p.searchQuery != "" && !p.jumpMatch(1) {
				p.statusMsg = "pattern not found"
			}
		case 'N':
			p.focusedLink = -1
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
		case 'P':
			return Result{Action: ActionOpenPlugins, TopLine: p.topLine}, true
		case 'v':
			if p.allowVisual {
				return Result{Action: ActionToggleVisual, TopLine: p.topLine}, true
			}
			if p.hasExtraAction('v') {
				return Result{Action: ActionPluginKey, PluginKey: 'v', TopLine: p.topLine}, true
			}
			p.tryToggleTransform('v')
		default:
			if p.hasExtraAction(ev.Rune) {
				return Result{Action: ActionPluginKey, PluginKey: ev.Rune, TopLine: p.topLine}, true
			}
			p.tryToggleTransform(ev.Rune)
		}
	}
	p.clampTop(bodyH)
	return Result{}, false
}

func (p *Pager) copyClipboard(text, okMsg string) {
	if p.copyOut != nil {
		if err := term.CopyOSC52(p.copyOut, text); err != nil {
			p.statusMsg = "copy failed: " + err.Error()
			return
		}
	}
	p.statusMsg = okMsg
}

func (p *Pager) activateLink(link lang.Link) (Result, bool) {
	if link.External {
		p.copyClipboard(link.Target, "copied URL: "+link.Target)
		return Result{}, false
	}
	return Result{Action: ActionFollowLink, Link: link, TopLine: p.topLine}, true
}

func (p *Pager) linkAtRow(mouseY int) (lang.Link, bool) {
	for i, r := range p.visibleLinkRows {
		if r == mouseY && i < len(p.visibleLinks) {
			return p.visibleLinks[i], true
		}
	}
	return lang.Link{}, false
}

func (p *Pager) hasExtraAction(key rune) bool {
	for _, ea := range p.extraActions {
		if ea.Key == key {
			return true
		}
	}
	return false
}

func (p *Pager) tryToggleTransform(key rune) bool {
	for i, sp := range p.transforms {
		if sp.Key == key {
			p.toggleTransformIndex(i)
			return true
		}
	}
	return false
}

func (p *Pager) toggleTransformIndex(idx int) {
	p.focusedLink = -1
	if p.activeTransform == idx {
		p.buf = p.origBuf
		p.activeTransform = -1
		p.transformed = false
		p.cache.Reset(p.lang)
		p.rebuildFilter()
		p.rebuildMatches()
		return
	}
	p.applyTransformIndex(idx)
}

func (p *Pager) applyTransformIndex(idx int) {
	if idx < 0 || idx >= len(p.transforms) || p.transforms[idx].Transform == nil {
		return
	}
	sp := p.transforms[idx]
	if p.origBuf.Size() > guard.MaxTransformBytes {
		p.statusMsg = fmt.Sprintf("transform skipped: file exceeds %d MiB limit", guard.MaxTransformBytes/(1024*1024))
		return
	}
	out, err := sp.Transform(p.origBuf.Bytes())
	if err != nil {
		p.statusMsg = "transform error: " + err.Error()
		return
	}
	p.buf = buffer.FromBytes(p.origBuf.Name(), out)
	p.activeTransform = idx
	p.transformed = true
	p.cache.Reset(p.lang)
	p.rebuildFilter()
	p.rebuildMatches()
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

const maxIndexedMatchLines = 1_000_000

func (p *Pager) rebuildFilter() {
	p.filteredIdx = p.filteredIdx[:0]
	if p.filterQuery == "" {
		return
	}
	n := p.buf.LineCount()
	for i := 0; i < n; i++ {
		if hasMatch(p.buf.Line(i), p.filterQuery) {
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
	limit := min(total, maxIndexedMatchLines)
	for i := 0; i < limit; i++ {
		if hasMatch(p.buf.Line(p.realLineIndex(i)), p.searchQuery) {
			p.matchLines = append(p.matchLines, i)
		}
	}
}

func (p *Pager) searchMatchBadge() string {
	if p.searchQuery == "" || len(p.matchLines) == 0 {
		return ""
	}
	idx := sort.SearchInts(p.matchLines, p.topLine)
	cur := idx + 1
	if idx >= len(p.matchLines) {
		cur = len(p.matchLines)
	}
	return fmt.Sprintf("[%d/%d]", cur, len(p.matchLines))
}

func pagerHelpLines(p *Pager) []string {
	lines := []string{
		"j / k, ↑ / ↓     Scroll line down / up",
		"Space / b        Page down / up",
		"H / L            Scroll horizontally left / right",
		"g / G            Top / bottom (live follow)",
		"/  n / N         Smartcase search / next / prev",
		"f  (Esc clears)  Filter visible lines",
		"l / w            Toggle line numbers / word wrap",
		"r                Reload file from disk",
		"y                Copy focused link or file path (OSC 52)",
		"Tab / Shift-Tab  Cycle visible links (Esc clears focus)",
		"Enter            Open local link or copy URL (OSC 52)",
		"Home / Ctrl-O / [ / ]  History back / forward or parent dir",
	}
	for _, sp := range p.transforms {
		lines = append(lines, fmt.Sprintf("%c                Toggle %s", sp.Key, sp.Label))
	}
	if p.allowVisual {
		lines = append(lines, "v                Visual page / cover view")
	}
	for _, ea := range p.extraActions {
		if ea.HelpLine != "" && !(p.allowVisual && ea.Key == 'v') {
			lines = append(lines, ea.HelpLine)
		}
	}
	if p.multiFile {
		lines = append(lines, "{ / }            Prev / next CLI file")
	}
	if p.cfg.Browse {
		lines = append(lines, "← / →  Home / u  Prev/next sibling / parent dir")
	}
	lines = append(lines, "P                Open Plugins & Mods drawer")
	lines = append(lines, "q                Quit")
	return lines
}

func (p *Pager) jumpMatch(dir int) bool {
	total := p.viewLineCount()
	if total == 0 || p.searchQuery == "" {
		return false
	}
	if total <= maxIndexedMatchLines {
		if len(p.matchLines) == 0 {
			p.rebuildMatches()
		}
		if len(p.matchLines) == 0 {
			return false
		}
		if dir > 0 {
			idx := sort.Search(len(p.matchLines), func(i int) bool { return p.matchLines[i] > p.topLine })
			if idx >= len(p.matchLines) {
				idx = 0
			}
			p.topLine = p.matchLines[idx]
		} else {
			idx := sort.SearchInts(p.matchLines, p.topLine) - 1
			if idx < 0 {
				idx = len(p.matchLines) - 1
			}
			p.topLine = p.matchLines[idx]
		}
		p.follow = false
		return true
	}
	for step := 1; step <= total; step++ {
		idx := (p.topLine + dir*step + total) % total
		if hasMatch(p.buf.Line(p.realLineIndex(idx)), p.searchQuery) {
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
	if p.activeTransform >= 0 {
		p.applyTransformIndex(p.activeTransform)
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
