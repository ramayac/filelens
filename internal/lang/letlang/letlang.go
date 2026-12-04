package letlang

import (
	"bytes"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
)

// Language implements highlighting for .let (and .lrc) structured text/lyrics/letter files.
type Language struct{}

func New() Language { return Language{} }

func (Language) Name() string { return "LET" }

func (Language) Match(filename string, _ []byte) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".let" || ext == ".lrc"
}

func (Language) LexLine(line []byte, state lang.State, dst []lang.Span) ([]lang.Span, lang.State) {
	n := len(line)
	if n == 0 {
		return dst, state
	}
	trimmed := bytes.TrimLeft(line, " \t")
	if len(trimmed) == 0 {
		return dst, state
	}

	// Comments (# or ;)
	if trimmed[0] == '#' || trimmed[0] == ';' {
		dst = append(dst, lang.Span{Start: 0, End: n, Kind: lang.TkComment})
		return dst, state
	}

	// Bracketed tags/timestamps: [00:12.34] or [ti:Title] or [SECTION]
	if trimmed[0] == '[' {
		if close := bytes.IndexByte(line, ']'); close > 0 {
			dst = append(dst, lang.Span{Start: 0, End: close + 1, Kind: lang.TkDirective})
			if close+1 < n {
				dst = append(dst, lang.Span{Start: close + 1, End: n, Kind: lang.TkString})
			}
			return dst, state
		}
	}

	// Key: Value or Key = Value header lines
	if sep := bytes.IndexAny(line, ":="); sep > 0 && sep < 28 {
		dst = append(dst, lang.Span{Start: 0, End: sep, Kind: lang.TkKey})
		dst = append(dst, lang.Span{Start: sep, End: sep + 1, Kind: lang.TkOperator})
		if sep+1 < n {
			dst = append(dst, lang.Span{Start: sep + 1, End: n, Kind: lang.TkString})
		}
		return dst, state
	}

	return dst, state
}
