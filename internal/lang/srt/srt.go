package srt

import (
	"bytes"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
)

// Language implements SubRip (.srt) subtitle syntax highlighting.
type Language struct{}

func New() Language { return Language{} }

func (Language) Name() string { return "SRT Subtitles" }

func (Language) Match(filename string, _ []byte) bool {
	return strings.ToLower(filepath.Ext(filename)) == ".srt"
}

func (Language) LexLine(line []byte, state lang.State, dst []lang.Span) ([]lang.Span, lang.State) {
	n := len(line)
	if n == 0 {
		return dst, state
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return dst, state
	}

	// Cue sequence number (all digits)
	if isAllDigits(trimmed) {
		dst = append(dst, lang.Span{Start: 0, End: n, Kind: lang.TkNumber})
		return dst, state
	}

	// Timestamp range: 00:01:23,450 --> 00:01:26,000
	if arrow := bytes.Index(line, []byte("-->")); arrow > 0 {
		dst = append(dst, lang.Span{Start: 0, End: arrow, Kind: lang.TkType})
		dst = append(dst, lang.Span{Start: arrow, End: arrow + 3, Kind: lang.TkOperator})
		if arrow+3 < n {
			dst = append(dst, lang.Span{Start: arrow + 3, End: n, Kind: lang.TkType})
		}
		return dst, state
	}

	// Subtitle text with inline HTML-style formatting tags (<i>, <b>, <font ...>)
	i := 0
	for i < n {
		if line[i] == '<' {
			if close := bytes.IndexByte(line[i+1:], '>'); close >= 0 {
				dst = append(dst, lang.Span{Start: i, End: i + 1 + close + 1, Kind: lang.TkTag})
				i += close + 2
				continue
			}
		}
		i++
	}
	return dst, state
}

func isAllDigits(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
