package json

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
)

// Language implements JSON/JSONL syntax highlighting and 'p' pretty-printing.
type Language struct{}

func New() Language { return Language{} }

func (Language) Name() string { return "JSON" }

func (Language) Match(filename string, _ []byte) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".json" || ext == ".jsonl" || ext == ".ndjson"
}

func (Language) LexLine(line []byte, state lang.State, dst []lang.Span) ([]lang.Span, lang.State) {
	n := len(line)
	i := 0
	for i < n {
		c := line[i]
		if c == '"' {
			start := i
			i++
			for i < n {
				if line[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if line[i] == '"' {
					i++
					break
				}
				i++
			}
			// Look ahead past spaces for ':' to distinguish object keys from string values.
			j := i
			for j < n && (line[j] == ' ' || line[j] == '\t') {
				j++
			}
			kind := lang.TkString
			if j < n && line[j] == ':' {
				kind = lang.TkKey
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: kind})
			continue
		}
		if (c >= '0' && c <= '9') || (c == '-' && i+1 < n && line[i+1] >= '0' && line[i+1] <= '9') {
			start := i
			i++
			for i < n && ((line[i] >= '0' && line[i] <= '9') || line[i] == '.' || line[i] == 'e' || line[i] == 'E' || line[i] == '+' || line[i] == '-') {
				i++
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkNumber})
			continue
		}
		if c == 't' && i+4 <= n && string(line[i:i+4]) == "true" {
			dst = append(dst, lang.Span{Start: i, End: i + 4, Kind: lang.TkKeyword})
			i += 4
			continue
		}
		if c == 'f' && i+5 <= n && string(line[i:i+5]) == "false" {
			dst = append(dst, lang.Span{Start: i, End: i + 5, Kind: lang.TkKeyword})
			i += 5
			continue
		}
		if c == 'n' && i+4 <= n && string(line[i:i+4]) == "null" {
			dst = append(dst, lang.Span{Start: i, End: i + 4, Kind: lang.TkKeyword})
			i += 4
			continue
		}
		if c == '{' || c == '}' || c == '[' || c == ']' || c == ':' || c == ',' {
			dst = append(dst, lang.Span{Start: i, End: i + 1, Kind: lang.TkOperator})
		}
		i++
	}
	return dst, state
}

// ToggleKey returns 'p' for on-the-fly JSON pretty-printing.
func (Language) ToggleKey() rune { return 'p' }

// ToggleLabel returns the status bar label for the transform.
func (Language) ToggleLabel() string { return "pretty" }

// Transform pretty-prints JSON (or falls back to per-line pretty-print for JSONL).
func (Language) Transform(src []byte) ([]byte, error) {
	var out bytes.Buffer
	if err := json.Indent(&out, src, "", "  "); err == nil {
		out.WriteByte('\n')
		return out.Bytes(), nil
	}
	// Try JSONL line-by-line
	lines := bytes.Split(src, []byte("\n"))
	out.Reset()
	for _, l := range lines {
		trimmed := bytes.TrimSpace(l)
		if len(trimmed) == 0 {
			continue
		}
		var item bytes.Buffer
		if err := json.Indent(&item, trimmed, "", "  "); err == nil {
			out.Write(item.Bytes())
		} else {
			out.Write(l)
		}
		out.WriteByte('\n')
	}
	return out.Bytes(), nil
}
