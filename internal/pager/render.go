package pager

import (
	"bytes"
	"fmt"
	"io"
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

	gutterW := numDigits(endLine)
	var spans []lang.Span
	var kindBuf []lang.TokenKind
	var out bytes.Buffer

	for i := startLine - 1; i < endLine; i++ {
		raw := buf.Line(i)
		safe := term.SanitizeESC(term.ExpandTabs(raw, cfg.TabSize), cfg.RawANSI)
		spans, state = language.LexLine(safe, state, spans[:0])

		out.Reset()
		if cfg.LineNumbers {
			if !cfg.NoColor {
				out.WriteString(theme.LineNum)
			}
			fmt.Fprintf(&out, "%*d │ ", gutterW, i+1)
			if !cfg.NoColor {
				out.WriteString(term.Reset)
			}
		}
		kindBuf = writeHighlightedSlice(&out, safe, 0, len(safe), spans, nil, theme, cfg.NoColor, kindBuf)
		out.WriteByte('\n')
		if _, err := w.Write(out.Bytes()); err != nil {
			return err
		}
	}
	return nil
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

// findMatches returns [start, end) byte intervals of query in line using vim smartcase.
func findMatches(line []byte, query string) [][2]int {
	if query == "" || len(line) == 0 {
		return nil
	}
	caseSensitive := hasUpper(query)
	var hay, needle string
	if caseSensitive {
		hay = string(line)
		needle = query
	} else {
		hay = strings.ToLower(string(line))
		needle = strings.ToLower(query)
	}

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

func hasUpper(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			return true
		}
	}
	return false
}
