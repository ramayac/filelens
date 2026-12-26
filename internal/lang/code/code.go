// Package code provides compact, table-driven syntax highlighters for common
// programming, scripting, config, and packaging languages (Shell, YAML, Python,
// Java, Processing, TypeScript/JavaScript/Node/p5.js, CSS, Nix, and RPM Spec).
package code

import (
	"bytes"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
)

const (
	stNone lang.State = iota
	stBlockComment
	stTripleDouble
	stTripleSingle
	stNixMultiStr
	stBacktick
)

// Spec describes a language grammar for the shared table-driven lexer.
type Spec struct {
	LangName        string
	Exts            []string // lowercase extensions including leading dot
	Names           []string // exact lowercase basenames
	Shebangs        []string // substrings matched on "#!" first line
	LineComment     string   // "//" or "#"
	BlockComment    bool     // supports /* ... */
	BacktickStrings bool     // supports multiline `...`
	TripleQuotes    bool     // supports Python """...""" and '''...'''
	NixMultiStr     bool     // supports Nix ''...''
	DollarVars      bool     // highlights $VAR / ${VAR}
	AtDirectives    bool     // highlights @decorator / @annotation / @media
	PercentMacros   bool     // highlights RPM %section / %{macro}
	HashHex         bool     // highlights #hex / #id tokens (CSS)
	CSSProps        bool     // highlights hyphenated property: keys and !important (CSS)
	Keywords        map[string]struct{}
	Types           map[string]struct{}
}

// Language implements lang.Language using Spec.
type Language struct {
	spec Spec
}

// New creates a Language from a Spec.
func New(s Spec) *Language { return &Language{spec: s} }

func (l *Language) Name() string { return l.spec.LangName }

func (l *Language) Match(filename string, firstLine []byte) bool {
	base := strings.ToLower(filepath.Base(filename))
	for _, n := range l.spec.Names {
		if base == n {
			return true
		}
	}
	ext := strings.ToLower(filepath.Ext(base))
	for _, e := range l.spec.Exts {
		if ext == e {
			return true
		}
	}
	if len(l.spec.Shebangs) > 0 && bytes.HasPrefix(firstLine, []byte("#!")) {
		low := strings.ToLower(string(firstLine))
		for _, sb := range l.spec.Shebangs {
			if strings.Contains(low, sb) {
				return true
			}
		}
	}
	return false
}

var resumeDelims = [...]struct {
	delim []byte
	kind  lang.TokenKind
}{
	stBlockComment: {[]byte("*/"), lang.TkComment},
	stTripleDouble: {[]byte(`"""`), lang.TkString},
	stTripleSingle: {[]byte(`'''`), lang.TkString},
	stNixMultiStr:  {[]byte(`''`), lang.TkString},
	stBacktick:     {[]byte("`"), lang.TkString},
}

func (l *Language) LexLine(line []byte, state lang.State, dst []lang.Span) ([]lang.Span, lang.State) {
	n := len(line)
	i := 0

	// Resume multiline states
	if int(state) > 0 && int(state) < len(resumeDelims) {
		r := resumeDelims[state]
		if end := bytes.Index(line, r.delim); end >= 0 {
			i = end + len(r.delim)
			dst = append(dst, lang.Span{Start: 0, End: i, Kind: r.kind})
			state = stNone
		} else {
			return append(dst, lang.Span{Start: 0, End: n, Kind: r.kind}), state
		}
	}

	// RPM Spec header "Key: value" on column 0
	if l.spec.PercentMacros && i == 0 && n > 0 && isIdentStart(line[0]) {
		if colon := bytes.IndexByte(line, ':'); colon > 0 {
			validKey := true
			for k := 0; k < colon; k++ {
				if !isIdentPart(line[k]) && line[k] != '-' && line[k] != '(' && line[k] != ')' {
					validKey = false
					break
				}
			}
			if validKey {
				dst = append(dst, lang.Span{Start: 0, End: colon + 1, Kind: lang.TkKey})
				i = colon + 1
			}
		}
	}

	for i < n {
		c := line[i]

		// Shebang
		if i == 0 && c == '#' && i+1 < n && line[i+1] == '!' {
			return append(dst, lang.Span{Start: 0, End: n, Kind: lang.TkDirective}), state
		}

		// Line comment
		if l.spec.LineComment == "#" && c == '#' {
			return append(dst, lang.Span{Start: i, End: n, Kind: lang.TkComment}), state
		}
		if l.spec.LineComment == "//" && c == '/' && i+1 < n && line[i+1] == '/' {
			return append(dst, lang.Span{Start: i, End: n, Kind: lang.TkComment}), state
		}

		// Block comment /* ... */
		if l.spec.BlockComment && c == '/' && i+1 < n && line[i+1] == '*' {
			if end := bytes.Index(line[i+2:], []byte("*/")); end >= 0 {
				dst = append(dst, lang.Span{Start: i, End: i + 2 + end + 2, Kind: lang.TkComment})
				i += 2 + end + 2
				continue
			}
			return append(dst, lang.Span{Start: i, End: n, Kind: lang.TkComment}), stBlockComment
		}

		// Python triple-quoted strings
		if l.spec.TripleQuotes && i+2 < n && ((c == '"' && line[i+1] == '"' && line[i+2] == '"') || (c == '\'' && line[i+1] == '\'' && line[i+2] == '\'')) {
			delim := line[i : i+3]
			if end := bytes.Index(line[i+3:], delim); end >= 0 {
				dst = append(dst, lang.Span{Start: i, End: i + 3 + end + 3, Kind: lang.TkString})
				i += 3 + end + 3
				continue
			}
			st := stTripleDouble
			if c == '\'' {
				st = stTripleSingle
			}
			return append(dst, lang.Span{Start: i, End: n, Kind: lang.TkString}), st
		}

		// Nix ''...'' multiline strings
		if l.spec.NixMultiStr && c == '\'' && i+1 < n && line[i+1] == '\'' {
			if end := bytes.Index(line[i+2:], []byte("''")); end >= 0 {
				dst = append(dst, lang.Span{Start: i, End: i + 2 + end + 2, Kind: lang.TkString})
				i += 2 + end + 2
				continue
			}
			return append(dst, lang.Span{Start: i, End: n, Kind: lang.TkString}), stNixMultiStr
		}

		// Backtick template/raw strings
		if l.spec.BacktickStrings && c == '`' {
			if end := bytes.IndexByte(line[i+1:], '`'); end >= 0 {
				dst = append(dst, lang.Span{Start: i, End: i + 1 + end + 1, Kind: lang.TkString})
				i += 1 + end + 1
				continue
			}
			return append(dst, lang.Span{Start: i, End: n, Kind: lang.TkString}), stBacktick
		}

		// Quoted strings ("..." or '...')
		if c == '"' || c == '\'' {
			end := ScanQuotedString(line, i)
			dst = append(dst, lang.Span{Start: i, End: end, Kind: lang.TkString})
			i = end
			continue
		}

		// Shell / Nix $VAR or ${VAR}
		if l.spec.DollarVars && c == '$' && i+1 < n {
			start := i
			i++
			if line[i] == '{' {
				if end := bytes.IndexByte(line[i:], '}'); end >= 0 {
					i += end + 1
				} else {
					i = n
				}
			} else {
				for i < n && (isIdentPart(line[i]) || line[i] == '?' || line[i] == '@' || line[i] == '#' || line[i] == '*') {
					i++
				}
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkAttr})
			continue
		}

		// @decorator / @Annotation / @media
		if l.spec.AtDirectives && c == '@' && i+1 < n && isIdentStart(line[i+1]) {
			start := i
			i++
			for i < n && (isIdentPart(line[i]) || line[i] == '-' || line[i] == '.') {
				i++
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkDirective})
			continue
		}

		// RPM %section or %{macro}
		if l.spec.PercentMacros && c == '%' && i+1 < n {
			start := i
			i++
			if line[i] == '{' {
				if end := bytes.IndexByte(line[i:], '}'); end >= 0 {
					i += end + 1
				} else {
					i = n
				}
				dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkAttr})
				continue
			}
			if isIdentStart(line[i]) {
				for i < n && isIdentPart(line[i]) {
					i++
				}
				dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkDirective})
				continue
			}
		}

		// CSS #hex color or ID selector
		if l.spec.HashHex && c == '#' && i+1 < n && isIdentPart(line[i+1]) {
			start := i
			i++
			for i < n && (isIdentPart(line[i]) || line[i] == '-') {
				i++
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkNumber})
			continue
		}

		// Numbers
		if c >= '0' && c <= '9' {
			start := i
			for i < n && (isIdentPart(line[i]) || line[i] == '.' || line[i] == '%') {
				i++
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkNumber})
			continue
		}

		// CSS properties (font-size:) and !important
		if l.spec.CSSProps && (isIdentStart(c) || c == '-') {
			start := i
			for i < n && (isIdentPart(line[i]) || line[i] == '-') {
				i++
			}
			if i < n && line[i] == ':' {
				dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkKey})
			} else if bytes.Equal(line[start:i], []byte("important")) && start > 0 && line[start-1] == '!' {
				dst = append(dst, lang.Span{Start: start - 1, End: i, Kind: lang.TkKeyword})
			}
			continue
		}

		// Identifiers -> Keyword / Type
		if isIdentStart(c) {
			start := i
			for i < n && isIdentPart(line[i]) {
				i++
			}
			word := string(line[start:i])
			if _, ok := l.spec.Keywords[word]; ok {
				dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkKeyword})
			} else if _, ok := l.spec.Types[word]; ok {
				dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkType})
			}
			continue
		}

		i++
	}
	return dst, state
}

// ScanQuotedString scans a single- or double-quoted literal starting at line[start]
// (handling backslash escapes) and returns the exclusive end byte offset.
func ScanQuotedString(line []byte, start int) int {
	n := len(line)
	if start >= n {
		return n
	}
	quote := line[start]
	i := start + 1
	for i < n {
		if line[i] == '\\' && i+1 < n {
			i += 2
			continue
		}
		if line[i] == quote {
			return i + 1
		}
		i++
	}
	return i
}

// WordSet builds a lookup set from words.
func WordSet(words ...string) map[string]struct{} {
	m := make(map[string]struct{}, len(words))
	for _, w := range words {
		m[w] = struct{}{}
	}
	return m
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentPart(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}
