package term

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"unicode/utf8"

	"github.com/rivo/uniseg"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// ANSI control sequences.
const (
	AltScreenEnter = "\x1b[?1049h"
	AltScreenExit  = "\x1b[?1049l"
	CursorHide     = "\x1b[?25l"
	CursorShow     = "\x1b[?25h"
	CursorHome     = "\x1b[H"
	ClearScreen    = "\x1b[2J"
	ClearEOL       = "\x1b[K"
	SyncStart      = "\x1b[?2026h"
	SyncEnd        = "\x1b[?2026l"
	MouseEnable    = "\x1b[?1000h\x1b[?1006h"
	MouseDisable   = "\x1b[?1006l\x1b[?1000l"
	Reset          = "\x1b[0m"
	ReverseOn      = "\x1b[7m"
)

// IsTerminal reports whether f is connected to a TTY.
func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	return term.IsTerminal(int(f.Fd()))
}

// TTY manages raw terminal input/output and SIGWINCH resize events.
type TTY struct {
	in       *os.File
	out      *os.File
	ownIn    bool
	oldState *term.State
	mouse    bool
	restored bool
	mu       sync.Mutex
	resizeCh chan os.Signal
	keyCh    chan KeyEvent
}

// OpenTTY opens the controlling terminal (reopening /dev/tty if stdin is piped)
// and puts it into raw mode.
func OpenTTY(enableMouse bool) (*TTY, error) {
	in := os.Stdin
	ownIn := false
	if !IsTerminal(in) {
		f, err := os.Open("/dev/tty")
		if err != nil {
			return nil, fmt.Errorf("cannot open /dev/tty: %w", err)
		}
		in = f
		ownIn = true
	}

	oldState, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		if ownIn {
			_ = in.Close()
		}
		return nil, err
	}

	t := &TTY{
		in:       in,
		out:      os.Stdout,
		ownIn:    ownIn,
		oldState: oldState,
		mouse:    enableMouse,
		resizeCh: make(chan os.Signal, 1),
		keyCh:    make(chan KeyEvent, 32),
	}
	signal.Notify(t.resizeCh, unix.SIGWINCH)
	go t.readKeys()

	var initSeq bytes.Buffer
	initSeq.WriteString(AltScreenEnter)
	initSeq.WriteString(CursorHide)
	if enableMouse {
		initSeq.WriteString(MouseEnable)
	}
	_, _ = t.out.Write(initSeq.Bytes())

	return t, nil
}

// NewTestTTY constructs a deterministic 80x24 non-raw TTY backed by out and pre-queued keys for unit tests.
func NewTestTTY(out *os.File, keys ...KeyEvent) *TTY {
	ch := make(chan KeyEvent, len(keys))
	for _, k := range keys {
		ch <- k
	}
	close(ch)
	return &TTY{
		out:      out,
		restored: true,
		resizeCh: make(chan os.Signal),
		keyCh:    ch,
	}
}

// Out returns the terminal output writer.
func (t *TTY) Out() io.Writer { return t.out }

// Keys returns the single shared channel of decoded keyboard/mouse events.
func (t *TTY) Keys() <-chan KeyEvent { return t.keyCh }

func (t *TTY) readKeys() {
	defer close(t.keyCh)
	buf := make([]byte, 64)
	for {
		n, err := t.in.Read(buf)
		if n > 0 {
			data := buf[:n]
			for len(data) > 0 {
				ev, consumed := ParseKey(data)
				if consumed <= 0 {
					break
				}
				data = data[consumed:]
				t.keyCh <- ev
			}
		}
		if err != nil {
			return
		}
	}
}

// ResizeCh returns a channel notified on terminal resize (SIGWINCH).
func (t *TTY) ResizeCh() <-chan os.Signal { return t.resizeCh }

// Size returns current (width, height) in cells.
func (t *TTY) Size() (int, int) {
	w, h, err := term.GetSize(int(t.out.Fd()))
	if err != nil || w <= 0 || h <= 0 {
		return 80, 24
	}
	return w, h
}

// Restore returns the terminal to cooked mode and exits the alternate screen.
// Safe to call multiple times (idempotent).
func (t *TTY) Restore() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.restored {
		return
	}
	t.restored = true
	signal.Stop(t.resizeCh)

	var exitSeq bytes.Buffer
	if t.mouse {
		exitSeq.WriteString(MouseDisable)
	}
	exitSeq.WriteString(Reset)
	exitSeq.WriteString(CursorShow)
	exitSeq.WriteString(AltScreenExit)
	_, _ = t.out.Write(exitSeq.Bytes())

	if t.oldState != nil {
		_ = term.Restore(int(t.in.Fd()), t.oldState)
	}
	if t.ownIn {
		_ = t.in.Close()
	}
}

// Screen buffers an entire terminal frame for flicker-free synchronized single-write flushes.
type Screen struct {
	out io.Writer
	buf bytes.Buffer
}

// NewScreen creates a Screen writing frames to out.
func NewScreen(out io.Writer) *Screen {
	s := &Screen{out: out}
	s.buf.Grow(8192)
	return s
}

// SetOutput updates the target writer so a single Screen can be reused across frames
// without re-allocating the underlying frame buffer.
func (s *Screen) SetOutput(out io.Writer) {
	s.out = out
}

// BeginFrame resets the frame buffer and emits SyncStart + CursorHome.
func (s *Screen) BeginFrame() {
	s.buf.Reset()
	s.buf.WriteString(SyncStart)
	s.buf.WriteString(CursorHome)
}

// EndFrame emits SyncEnd and flushes the entire frame in a single write.
func (s *Screen) EndFrame() error {
	s.buf.WriteString(SyncEnd)
	_, err := s.out.Write(s.buf.Bytes())
	return err
}

// Buf returns the underlying frame buffer for direct writing.
func (s *Screen) Buf() *bytes.Buffer {
	return &s.buf
}

func isPrintableASCII[S ~string | ~[]byte](s S) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func sgrSeqLen[S ~string | ~[]byte](s S, i int) int {
	if i+2 >= len(s) || s[i] != 0x1b || s[i+1] != '[' {
		return 0
	}
	j := i + 2
	for j < len(s) && ((s[j] >= '0' && s[j] <= '9') || s[j] == ';' || s[j] == ':') {
		j++
	}
	if j < len(s) && s[j] == 'm' {
		return j + 1 - i
	}
	return 0
}

// DisplayWidth returns the terminal cell width of s using Unicode grapheme clusters.
// Correctly handles CJK wide characters, ZWJ emojis, skin-tone modifiers, and flags.
func DisplayWidth(s string) int {
	if isPrintableASCII(s) {
		return len(s)
	}
	return uniseg.StringWidth(s)
}

// TruncateCols truncates s to at most maxCols terminal cells, appending "…" when clipped,
// and returns (truncatedString, displayWidth).
func TruncateCols(s string, maxCols int) (string, int) {
	if maxCols <= 0 {
		return "", 0
	}
	w := DisplayWidth(s)
	if w <= maxCols {
		return s, w
	}
	if maxCols == 1 {
		return "…", 1
	}
	cut, used := SliceCols(s, 0, maxCols-1)
	return cut + "…", used + 1
}

// TrimLastRune removes the final UTF-8 rune from s without corrupting multi-byte characters.
func TrimLastRune(s string) string {
	if s == "" {
		return ""
	}
	_, size := utf8.DecodeLastRuneInString(s)
	return s[:len(s)-size]
}

// SliceColsRange extracts the visible substring starting at terminal column startCol
// for at most maxCols cells, skipping CSI SGR (\x1b[...m) sequences so they do not
// consume display width, and returns (visibleText, colsUsed, startByte, endByte).
func SliceColsRange(s string, startCol, maxCols int) (string, int, int, int) {
	if maxCols <= 0 || s == "" {
		return "", 0, 0, 0
	}
	if startCol >= 0 {
		limit := min(len(s), startCol+maxCols)
		if isPrintableASCII(s[:limit]) {
			if startCol >= len(s) {
				return "", 0, len(s), len(s)
			}
			return s[startCol:limit], limit - startCol, startCol, limit
		}
	}
	var out bytes.Buffer
	col := 0
	used := 0
	startByte := -1
	endByte := 0
	i := 0
	for i < len(s) {
		// Pass through CSI SGR escape sequences without consuming display columns.
		if n := sgrSeqLen(s, i); n > 0 {
			if col >= startCol && used < maxCols {
				out.WriteString(s[i : i+n])
			}
			i += n
			continue
		}

		// Decode next grapheme cluster up to the next ESC byte.
		segEnd := i + 1
		for segEnd < len(s) && s[segEnd] != 0x1b {
			segEnd++
		}
		gr := uniseg.NewGraphemes(s[i:segEnd])
		for gr.Next() {
			gStr := gr.Str()
			p0, p1 := gr.Positions()
			gStart := i + p0
			gEnd := i + p1
			w := gr.Width()
			if w == 0 {
				if col >= startCol && used > 0 {
					out.WriteString(gStr)
					endByte = gEnd
				}
				continue
			}
			if col+w <= startCol {
				col += w
				continue
			}
			if col < startCol && col+w > startCol {
				if used+1 <= maxCols {
					out.WriteByte(' ')
					used++
				}
				col += w
				continue
			}
			if used+w > maxCols {
				if startByte < 0 {
					startByte = gStart
					endByte = gStart
				}
				return out.String(), used, startByte, endByte
			}
			if startByte < 0 {
				startByte = gStart
			}
			out.WriteString(gStr)
			col += w
			used += w
			endByte = gEnd
		}
		i = segEnd
	}
	if startByte < 0 {
		startByte = len(s)
		endByte = len(s)
	}
	return out.String(), used, startByte, endByte
}

// SliceBytesColsRange returns (visibleBytes, colsUsed, startByte, endByte) for line[startCol:startCol+maxCols]
// without converting the entire line to string when printable ASCII suffices.
func SliceBytesColsRange(line []byte, startCol, maxCols int) ([]byte, int, int, int) {
	if maxCols <= 0 || len(line) == 0 {
		return nil, 0, 0, 0
	}
	if startCol >= 0 {
		limit := min(len(line), startCol+maxCols)
		if isPrintableASCII(line[:limit]) {
			if startCol >= len(line) {
				return nil, 0, len(line), len(line)
			}
			return line[startCol:limit], limit - startCol, startCol, limit
		}
	}
	vis, used, sByte, eByte := SliceColsRange(string(line), startCol, maxCols)
	return []byte(vis), used, sByte, eByte
}

// SliceCols extracts the visible substring starting at terminal column startCol
// for at most maxCols cells, never splitting a multi-codepoint grapheme cluster.
func SliceCols(s string, startCol, maxCols int) (string, int) {
	vis, used, _, _ := SliceColsRange(s, startCol, maxCols)
	return vis, used
}

// WrapChunk represents one visual row produced by WordWrapRanges.
type WrapChunk struct {
	Text      string
	StartByte int
	EndByte   int
}

// WordWrapRanges splits s into visual rows of at most maxCols display columns,
// breaking on whitespace boundaries when possible and falling back to grapheme-safe
// character wrapping for tokens wider than maxCols. CSI SGR sequences consume 0 columns.
func WordWrapRanges(s string, maxCols int) []WrapChunk {
	if s == "" {
		return []WrapChunk{{Text: "", StartByte: 0, EndByte: 0}}
	}
	if maxCols <= 0 || (len(s) <= maxCols && isPrintableASCII(s)) {
		return []WrapChunk{{Text: s, StartByte: 0, EndByte: len(s)}}
	}

	type token struct {
		start int
		end   int
		width int
		space bool
	}

	// Tokenize into graphemes and zero-width SGR escapes once.
	var toks []token
	i := 0
	for i < len(s) {
		if n := sgrSeqLen(s, i); n > 0 {
			toks = append(toks, token{start: i, end: i + n, width: 0})
			i += n
			continue
		}
		segEnd := i + 1
		for segEnd < len(s) && s[segEnd] != 0x1b {
			segEnd++
		}
		gr := uniseg.NewGraphemes(s[i:segEnd])
		for gr.Next() {
			gStr := gr.Str()
			p0, p1 := gr.Positions()
			toks = append(toks, token{
				start: i + p0,
				end:   i + p1,
				width: gr.Width(),
				space: gStr == " " || gStr == "\t",
			})
		}
		i = segEnd
	}

	var chunks []WrapChunk
	rowStart := 0
	for rowStart < len(toks) {
		col := 0
		hasNonSpace := false
		lastBreakIdx := -1 // index of whitespace token suitable for word wrap
		idx := rowStart
		for idx < len(toks) {
			tk := toks[idx]
			if tk.width > 0 && col+tk.width > maxCols {
				break
			}
			col += tk.width
			if tk.space {
				if hasNonSpace {
					lastBreakIdx = idx
				}
			} else if tk.width > 0 {
				hasNonSpace = true
			}
			idx++
		}

		// Entire remaining line fits in maxCols.
		if idx >= len(toks) {
			sb := toks[rowStart].start
			eb := toks[len(toks)-1].end
			chunks = append(chunks, WrapChunk{Text: s[sb:eb], StartByte: sb, EndByte: eb})
			break
		}

		// Guarantee forward progress even if a single wide grapheme exceeds maxCols.
		if idx == rowStart {
			idx = rowStart + 1
		}

		// Prefer breaking at the last whitespace boundary on this row.
		if lastBreakIdx >= rowStart {
			// Trim trailing spaces before the break.
			endIdx := lastBreakIdx
			for endIdx > rowStart && toks[endIdx-1].space {
				endIdx--
			}
			if endIdx > rowStart {
				sb := toks[rowStart].start
				eb := toks[endIdx-1].end
				chunks = append(chunks, WrapChunk{Text: s[sb:eb], StartByte: sb, EndByte: eb})
			} else {
				sb := toks[rowStart].start
				chunks = append(chunks, WrapChunk{Text: "", StartByte: sb, EndByte: sb})
			}
			// Skip the separating whitespace token(s) at the start of the next wrapped row.
			nextStart := lastBreakIdx + 1
			for nextStart < len(toks) && toks[nextStart].space {
				nextStart++
			}
			rowStart = nextStart
			continue
		}

		// If the overflowing token itself is whitespace, skip it so the next row starts cleanly.
		if toks[idx].space && hasNonSpace {
			sb := toks[rowStart].start
			eb := toks[idx-1].end
			chunks = append(chunks, WrapChunk{Text: s[sb:eb], StartByte: sb, EndByte: eb})
			nextStart := idx + 1
			for nextStart < len(toks) && toks[nextStart].space {
				nextStart++
			}
			rowStart = nextStart
			continue
		}

		// No whitespace break available on this row: fall back to character wrap.
		sb := toks[rowStart].start
		eb := toks[idx-1].end
		chunks = append(chunks, WrapChunk{Text: s[sb:eb], StartByte: sb, EndByte: eb})
		rowStart = idx
	}

	if len(chunks) == 0 {
		return []WrapChunk{{Text: "", StartByte: 0, EndByte: 0}}
	}
	return chunks
}

// ExpandTabs replaces '\t' bytes with spaces aligned to tabSize columns.
func ExpandTabs(line []byte, tabSize int) []byte {
	if tabSize <= 0 {
		tabSize = 4
	}
	if bytes.IndexByte(line, '\t') < 0 {
		return line
	}
	out := make([]byte, 0, len(line)+16)
	col := 0
	for _, b := range line {
		if b == '\t' {
			spaces := tabSize - (col % tabSize)
			for i := 0; i < spaces; i++ {
				out = append(out, ' ')
			}
			col += spaces
		} else {
			out = append(out, b)
			col++
		}
	}
	return out
}

// SanitizeESC neutralizes raw ESC and control bytes in untrusted input.
// When allowSGR is true (like less -R), CSI SGR sequences (\x1b[...m) pass through untouched.
func SanitizeESC(line []byte, allowSGR bool) []byte {
	needsWork := false
	for _, b := range line {
		if b < 0x20 && b != '\t' || b == 0x7f {
			needsWork = true
			break
		}
	}
	if !needsWork {
		return line
	}
	out := make([]byte, 0, len(line)+8)
	for i := 0; i < len(line); i++ {
		b := line[i]
		if b == 0x1b {
			if allowSGR {
				if n := sgrSeqLen(line, i); n > 0 {
					out = append(out, line[i:i+n]...)
					i += n - 1
					continue
				}
			}
			out = append(out, '^', '[')
			continue
		}
		if b < 0x20 && b != '\t' {
			out = append(out, '^', b+'@')
			continue
		}
		if b == 0x7f {
			out = append(out, '^', '?')
			continue
		}
		out = append(out, b)
	}
	return out
}
