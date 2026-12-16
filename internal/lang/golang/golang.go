package golang

import (
	"bytes"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/lang/code"
)

// Language implements Go syntax highlighting and import-path link discovery.
type Language struct {
	*code.Language
}

func New() Language {
	return Language{
		Language: code.New(code.Spec{
			LangName:        "Go",
			Exts:            []string{".go"},
			Names:           []string{"go.mod"},
			LineComment:     "//",
			BlockComment:    true,
			BacktickStrings: true,
			Keywords: code.WordSet(
				"break", "case", "chan", "const", "continue", "default", "defer", "else",
				"fallthrough", "for", "func", "go", "goto", "if", "import", "interface",
				"map", "package", "range", "return", "select", "struct", "switch", "type",
				"var", "true", "false", "nil", "iota",
			),
			Types: code.WordSet(
				"any", "bool", "byte", "comparable", "complex64", "complex128", "error",
				"float32", "float64", "int", "int8", "int16", "int32", "int64", "rune",
				"string", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
			),
		}),
	}
}

// FindLinks detects Go import strings on import lines so users can jump to local/stdlib packages.
func (Language) FindLinks(line []byte, lineNum int) []lang.Link {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) < 3 || bytes.HasPrefix(trimmed, []byte("//")) {
		return nil
	}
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
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.IndexByte("/.-_", c) >= 0) {
			return false
		}
	}
	return true
}
