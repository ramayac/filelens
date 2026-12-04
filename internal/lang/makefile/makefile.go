package makefile

import (
	"bytes"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
)

// Language implements Makefile syntax highlighting.
type Language struct{}

func New() Language { return Language{} }

func (Language) Name() string { return "Makefile" }

func (Language) Match(filename string, _ []byte) bool {
	base := filepath.Base(filename)
	lower := strings.ToLower(base)
	return lower == "makefile" || lower == "gnumakefile" || strings.HasSuffix(lower, ".mk")
}

func (Language) LexLine(line []byte, state lang.State, dst []lang.Span) ([]lang.Span, lang.State) {
	n := len(line)
	if n == 0 {
		return dst, state
	}
	trimmed := bytes.TrimLeft(line, " \t")
	if bytes.HasPrefix(trimmed, []byte("#")) {
		dst = append(dst, lang.Span{Start: 0, End: n, Kind: lang.TkComment})
		return dst, state
	}

	// Directive like .PHONY, include, ifeq, endif
	if bytes.HasPrefix(trimmed, []byte(".")) || bytes.HasPrefix(trimmed, []byte("include ")) ||
		bytes.HasPrefix(trimmed, []byte("ifeq")) || bytes.HasPrefix(trimmed, []byte("ifneq")) ||
		bytes.HasPrefix(trimmed, []byte("else")) || bytes.HasPrefix(trimmed, []byte("endif")) {
		end := bytes.IndexAny(line, " \t:")
		if end < 0 {
			end = n
		}
		dst = append(dst, lang.Span{Start: 0, End: end, Kind: lang.TkDirective})
		return lexVarsAndComments(line, end, dst), state
	}

	// Non-recipe line: check for target (`foo:`) or variable assignment (`FOO := bar`).
	if line[0] != '\t' {
		if eq := bytes.IndexByte(line, '='); eq > 0 {
			colon := bytes.IndexByte(line, ':')
			if colon < 0 || eq <= colon+1 {
				keyEnd := eq
				if keyEnd > 0 && (line[keyEnd-1] == ':' || line[keyEnd-1] == '?' || line[keyEnd-1] == '+') {
					keyEnd--
				}
				dst = append(dst, lang.Span{Start: 0, End: keyEnd, Kind: lang.TkKey})
				dst = append(dst, lang.Span{Start: keyEnd, End: eq + 1, Kind: lang.TkOperator})
				return lexVarsAndComments(line, eq+1, dst), state
			}
		}
		if colon := bytes.IndexByte(line, ':'); colon > 0 {
			dst = append(dst, lang.Span{Start: 0, End: colon, Kind: lang.TkHeading})
			dst = append(dst, lang.Span{Start: colon, End: colon + 1, Kind: lang.TkOperator})
			return lexVarsAndComments(line, colon+1, dst), state
		}
	}

	return lexVarsAndComments(line, 0, dst), state
}

func lexVarsAndComments(line []byte, start int, dst []lang.Span) []lang.Span {
	n := len(line)
	for i := start; i < n; i++ {
		if line[i] == '#' {
			dst = append(dst, lang.Span{Start: i, End: n, Kind: lang.TkComment})
			return dst
		}
		if line[i] == '$' && i+1 < n {
			if line[i+1] == '(' || line[i+1] == '{' {
				closeCh := byte(')')
				if line[i+1] == '{' {
					closeCh = '}'
				}
				end := bytes.IndexByte(line[i+2:], closeCh)
				if end >= 0 {
					dst = append(dst, lang.Span{Start: i, End: i + 2 + end + 1, Kind: lang.TkType})
					i += 2 + end
					continue
				}
			} else {
				dst = append(dst, lang.Span{Start: i, End: i + 2, Kind: lang.TkType})
				i++
				continue
			}
		}
		if line[i] == '"' || line[i] == '\'' {
			q := line[i]
			s := i
			i++
			for i < n && line[i] != q {
				i++
			}
			if i < n {
				i++
			}
			dst = append(dst, lang.Span{Start: s, End: i, Kind: lang.TkString})
			i--
		}
	}
	return dst
}
