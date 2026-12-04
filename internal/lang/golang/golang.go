package golang

import (
	"bytes"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
)

const (
	stNormal       lang.State = 0
	stBlockComment lang.State = 1
	stRawString    lang.State = 2
)

var keywords = map[string]struct{}{
	"break": {}, "case": {}, "chan": {}, "const": {}, "continue": {},
	"default": {}, "defer": {}, "else": {}, "fallthrough": {}, "for": {},
	"func": {}, "go": {}, "goto": {}, "if": {}, "import": {},
	"interface": {}, "map": {}, "package": {}, "range": {}, "return": {},
	"select": {}, "struct": {}, "switch": {}, "type": {}, "var": {},
	"true": {}, "false": {}, "nil": {}, "iota": {},
}

var types = map[string]struct{}{
	"any": {}, "bool": {}, "byte": {}, "comparable": {}, "complex64": {},
	"complex128": {}, "error": {}, "float32": {}, "float64": {}, "int": {},
	"int8": {}, "int16": {}, "int32": {}, "int64": {}, "rune": {},
	"string": {}, "uint": {}, "uint8": {}, "uint16": {}, "uint32": {},
	"uint64": {}, "uintptr": {},
}

// Language implements Go syntax highlighting and import-path link discovery.
type Language struct{}

func New() Language { return Language{} }

func (Language) Name() string { return "Go" }

func (Language) Match(filename string, _ []byte) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".go" || filename == "go.mod"
}

func (Language) LexLine(line []byte, state lang.State, dst []lang.Span) ([]lang.Span, lang.State) {
	n := len(line)
	i := 0

	for i < n {
		if state == stBlockComment {
			end := bytes.Index(line[i:], []byte("*/"))
			if end < 0 {
				dst = append(dst, lang.Span{Start: i, End: n, Kind: lang.TkComment})
				return dst, stBlockComment
			}
			dst = append(dst, lang.Span{Start: i, End: i + end + 2, Kind: lang.TkComment})
			i += end + 2
			state = stNormal
			continue
		}

		if state == stRawString {
			end := bytes.IndexByte(line[i:], '`')
			if end < 0 {
				dst = append(dst, lang.Span{Start: i, End: n, Kind: lang.TkString})
				return dst, stRawString
			}
			dst = append(dst, lang.Span{Start: i, End: i + end + 1, Kind: lang.TkString})
			i += end + 1
			state = stNormal
			continue
		}

		c := line[i]
		// Comments
		if c == '/' && i+1 < n {
			if line[i+1] == '/' {
				dst = append(dst, lang.Span{Start: i, End: n, Kind: lang.TkComment})
				return dst, stNormal
			}
			if line[i+1] == '*' {
				start := i
				i += 2
				end := bytes.Index(line[i:], []byte("*/"))
				if end < 0 {
					dst = append(dst, lang.Span{Start: start, End: n, Kind: lang.TkComment})
					return dst, stBlockComment
				}
				dst = append(dst, lang.Span{Start: start, End: i + end + 2, Kind: lang.TkComment})
				i += end + 2
				continue
			}
		}

		// Raw backtick string
		if c == '`' {
			start := i
			i++
			end := bytes.IndexByte(line[i:], '`')
			if end < 0 {
				dst = append(dst, lang.Span{Start: start, End: n, Kind: lang.TkString})
				return dst, stRawString
			}
			dst = append(dst, lang.Span{Start: start, End: i + end + 1, Kind: lang.TkString})
			i += end + 1
			continue
		}

		// Quoted string or rune literal
		if c == '"' || c == '\'' {
			quote := c
			start := i
			i++
			for i < n {
				if line[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if line[i] == quote {
					i++
					break
				}
				i++
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkString})
			continue
		}

		// Numbers
		if c >= '0' && c <= '9' {
			start := i
			i++
			for i < n && (isAlnum(line[i]) || line[i] == '.' || line[i] == '_') {
				i++
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkNumber})
			continue
		}

		// Identifiers / keywords / types
		if isIdentStart(c) {
			start := i
			i++
			for i < n && isAlnum(line[i]) {
				i++
			}
			word := string(line[start:i])
			if _, ok := keywords[word]; ok {
				dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkKeyword})
			} else if _, ok := types[word]; ok {
				dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkType})
			}
			continue
		}

		i++
	}
	return dst, state
}

// FindLinks detects Go import strings on import lines so users can jump to local/stdlib packages.
func (Language) FindLinks(line []byte, lineNum int) []lang.Link {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) < 3 || bytes.HasPrefix(trimmed, []byte("//")) {
		return nil
	}
	// Match either `import "pkg/path"` or indented `"pkg/path"` inside an import block.
	isImportLine := bytes.HasPrefix(trimmed, []byte("import ")) ||
		(len(line) > 0 && (line[0] == '\t' || line[0] == ' ') && (trimmed[0] == '"' || (len(trimmed) > 2 && bytes.Contains(trimmed, []byte(`"`)))))
	if !isImportLine {
		return nil
	}
	firstQ := bytes.IndexByte(line, '"')
	if firstQ < 0 {
		return nil
	}
	secondQ := bytes.IndexByte(line[firstQ+1:], '"')
	if secondQ <= 0 {
		return nil
	}
	target := string(line[firstQ+1 : firstQ+1+secondQ])
	if strings.ContainsAny(target, " \t") {
		return nil
	}
	// Heuristic: looks like a Go package path (stdlib like "fmt", "net/http", or module path with "/").
	if !isLikelyImportPath(target) {
		return nil
	}
	return []lang.Link{{
		Line:   lineNum,
		Start:  firstQ + 1,
		End:    firstQ + 1 + secondQ,
		Label:  target,
		Target: "go:" + target,
	}}
}

func isLikelyImportPath(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '/' || c == '.' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isAlnum(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}
