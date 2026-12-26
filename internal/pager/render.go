package pager

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/term"
)

// RenderCat writes the entire buffer with optional syntax highlighting and line numbers to w.
func RenderCat(w io.Writer, buf *buffer.Buffer, language lang.Language, cfg config.Config) error {
	return RenderRange(w, buf, language, cfg, 1, buf.LineCount())
}

// RenderRange writes 1-based inclusive line range [startLine, endLine] to w (Pane / Cat mode).
func RenderRange(w io.Writer, buf *buffer.Buffer, language lang.Language, cfg config.Config, startLine, endLine int) error {
	total := buf.LineCount()
	if total == 0 {
		return nil
	}
	if startLine < 1 {
		startLine = 1
	}
	if endLine <= 0 || endLine > total {
		endLine = total
	}
	if startLine > endLine {
		return nil
	}

	theme := lang.GetTheme(cfg.Theme)
	cache := lang.NewCache(language)
	state := cache.StateAt(startLine-1, buf.Line)

	digits := numDigits(endLine)
	wrapCols := 80
	if cols, err := strconv.Atoi(strings.TrimSpace(os.Getenv("COLUMNS"))); err == nil && cols >= 20 {
		wrapCols = cols
	}
	gutterCols := 0
	if cfg.LineNumbers {
		gutterCols = digits + 3
	}
	textW := max(wrapCols-gutterCols, 10)

	bw := bufio.NewWriterSize(w, 64*1024)
	var spans []lang.Span
	var kindBuf []lang.TokenKind
	var out bytes.Buffer

	for i := startLine - 1; i < endLine; i++ {
		raw := buf.Line(i)
		safe := term.SanitizeESC(term.ExpandTabs(raw, cfg.TabSize), cfg.RawANSI)
		spans, state = language.LexLine(safe, state, spans[:0])

		out.Reset()
		if cfg.Wrap {
			chunks := term.WordWrapRanges(string(safe), textW)
			for ci, ch := range chunks {
				if cfg.LineNumbers {
					writeGutter(&out, i+1, digits, ci > 0, theme, cfg.NoColor)
				}
				if cfg.RawANSI {
					out.WriteString(ch.Text)
				} else {
					kindBuf = writeHighlightedSlice(&out, safe, ch.StartByte, ch.EndByte, spans, nil, theme, cfg.NoColor, kindBuf)
				}
				out.WriteByte('\n')
			}
		} else {
			if cfg.LineNumbers {
				writeGutter(&out, i+1, digits, false, theme, cfg.NoColor)
			}
			if cfg.RawANSI {
				out.Write(safe)
			} else {
				kindBuf = writeHighlightedSlice(&out, safe, 0, len(safe), spans, nil, theme, cfg.NoColor, kindBuf)
			}
			out.WriteByte('\n')
		}
		if _, err := bw.Write(out.Bytes()); err != nil {
			return err
		}
	}
	return bw.Flush()
}

func writeGutter(dst *bytes.Buffer, lineNum, digits int, continuation bool, theme lang.Theme, noColor bool) {
	if !noColor {
		dst.WriteString(theme.LineNum)
	}
	if continuation {
		for range digits {
			dst.WriteByte(' ')
		}
		dst.WriteString(" │ ")
	} else {
		var numBuf [20]byte
		b := strconv.AppendInt(numBuf[:0], int64(lineNum), 10)
		for pad := digits - len(b); pad > 0; pad-- {
			dst.WriteByte(' ')
		}
		dst.Write(b)
		dst.WriteString(" │ ")
	}
	if !noColor {
		dst.WriteString(term.Reset)
	}
}

// writeHighlightedSlice renders line[startByte:endByte] applying syntax spans and
// search match overlays projected from full-line byte offsets. Reuses kindBuf so even
// 1 MB minified lines only allocate/touch the visible viewport slice.
func writeHighlightedSlice(dst *bytes.Buffer, line []byte, startByte, endByte int, spans []lang.Span, matches [][2]int, theme lang.Theme, noColor bool, kindBuf []lang.TokenKind) []lang.TokenKind {
	if startByte < 0 {
		startByte = 0
	}
	if endByte > len(line) {
		endByte = len(line)
	}
	if startByte >= endByte {
		return kindBuf
	}
	seg := line[startByte:endByte]
	if noColor || (len(spans) == 0 && len(matches) == 0) {
		dst.Write(seg)
		return kindBuf
	}

	n := len(seg)
	if cap(kindBuf) < n {
		kindBuf = make([]lang.TokenKind, n)
	} else {
		kindBuf = kindBuf[:n]
		clear(kindBuf)
	}

	for _, sp := range spans {
		s := max(sp.Start, startByte) - startByte
		e := min(sp.End, endByte) - startByte
		for i := s; i < e; i++ {
			kindBuf[i] = sp.Kind
		}
	}
	for _, m := range matches {
		s := max(m[0], startByte) - startByte
		e := min(m[1], endByte) - startByte
		for i := s; i < e; i++ {
			kindBuf[i] = lang.TkMatch
		}
	}

	cur := lang.TkPlain
	segStart := 0
	for i := 0; i < n; i++ {
		if kindBuf[i] != cur {
			if i > segStart {
				emitSegment(dst, seg[segStart:i], cur, theme)
			}
			cur = kindBuf[i]
			segStart = i
		}
	}
	if n > segStart {
		emitSegment(dst, seg[segStart:n], cur, theme)
	}
	return kindBuf
}

func emitSegment(dst *bytes.Buffer, seg []byte, kind lang.TokenKind, theme lang.Theme) {
	code := theme.Colors[kind]
	if code == "" {
		dst.Write(seg)
		return
	}
	dst.WriteString(code)
	dst.Write(seg)
	dst.WriteString(term.Reset)
}

func numDigits(n int) int {
	if n < 10 {
		return 1
	}
	d := 0
	for n > 0 {
		d++
		n /= 10
	}
	return d
}

// hasMatch reports whether line contains query under vim smartcase rules without heap allocations
// for ASCII queries.
func hasMatch(line []byte, query string) bool {
	qLen := len(query)
	if qLen == 0 || len(line) < qLen {
		return false
	}
	if hasUpper(query) {
		return indexExact(line, query) >= 0
	}
	if isASCIIString(query) {
		return indexFoldASCII(line, query) >= 0
	}
	return strings.Contains(strings.ToLower(string(line)), strings.ToLower(query))
}

// findMatches returns [start, end) byte intervals of query in line using vim smartcase.
func findMatches(line []byte, query string) [][2]int {
	qLen := len(query)
	if qLen == 0 || len(line) < qLen {
		return nil
	}
	caseSensitive := hasUpper(query)
	if caseSensitive || isASCIIString(query) {
		var out [][2]int
		off := 0
		for off+qLen <= len(line) {
			var idx int
			if caseSensitive {
				idx = indexExact(line[off:], query)
			} else {
				idx = indexFoldASCII(line[off:], query)
			}
			if idx < 0 {
				break
			}
			start := off + idx
			end := start + qLen
			out = append(out, [2]int{start, end})
			off = end
		}
		return out
	}

	hay := strings.ToLower(string(line))
	needle := strings.ToLower(query)
	var out [][2]int
	off := 0
	for off < len(hay) {
		idx := strings.Index(hay[off:], needle)
		if idx < 0 {
			break
		}
		start := off + idx
		end := start + len(needle)
		out = append(out, [2]int{start, end})
		off = end
	}
	return out
}

func indexExact(hay []byte, needle string) int {
	n := len(needle)
	if n == 0 {
		return 0
	}
	if n > len(hay) {
		return -1
	}
	b0 := needle[0]
	limit := len(hay) - n
	for i := 0; i <= limit; {
		rel := bytes.IndexByte(hay[i:limit+1], b0)
		if rel < 0 {
			return -1
		}
		pos := i + rel
		match := true
		for j := 1; j < n; j++ {
			if hay[pos+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return pos
		}
		i = pos + 1
	}
	return -1
}

// indexFoldASCII finds lowercase-ASCII needle in hay using case-insensitive ASCII folding
// without allocating strings or byte slices.
func indexFoldASCII(hay []byte, needleLower string) int {
	n := len(needleLower)
	if n == 0 {
		return 0
	}
	if n > len(hay) {
		return -1
	}
	b0 := needleLower[0]
	b0Up := b0
	if b0 >= 'a' && b0 <= 'z' {
		b0Up = b0 - 32
	}
	limit := len(hay) - n
	for i := 0; i <= limit; i++ {
		c := hay[i]
		if c != b0 && c != b0Up {
			continue
		}
		match := true
		for j := 1; j < n; j++ {
			hc := hay[i+j]
			if hc >= 'A' && hc <= 'Z' {
				hc |= 0x20
			}
			if hc != needleLower[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

func hasUpper(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			return true
		}
	}
	return false
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
