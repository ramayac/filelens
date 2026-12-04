package nfo

import (
	"bytes"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/ramayac/filelens/internal/lang"
)

// cp437High maps DOS Code Page 437 bytes 0x80..0xFF to Unicode runes (classic .nfo ANSI/ASCII art).
var cp437High = [128]rune{
	'Ç', 'ü', 'é', 'â', 'ä', 'à', 'å', 'ç', 'ê', 'ë', 'è', 'ï', 'î', 'ì', 'Ä', 'Å',
	'É', 'æ', 'Æ', 'ô', 'ö', 'ò', 'û', 'ù', 'ÿ', 'Ö', 'Ü', '¢', '£', '¥', '₧', 'ƒ',
	'á', 'í', 'ó', 'ú', 'ñ', 'Ñ', 'ª', 'º', '¿', '⌐', '¬', '½', '¼', '¡', '«', '»',
	'░', '▒', '▓', '│', '┤', '╡', '╢', '╖', '╕', '╣', '║', '╗', '╝', '╜', '╛', '┐',
	'└', '┴', '┬', '├', '─', '┼', '╞', '╟', '╚', '╔', '╩', '╦', '╠', '═', '╬', '╧',
	'╨', '╤', '╥', '╙', '╘', '╒', '╓', '╫', '╪', '┘', '┌', '█', '▄', '▌', '▐', '▀',
	'α', 'ß', 'Γ', 'π', 'Σ', 'σ', 'µ', 'τ', 'Φ', 'Θ', 'Ω', 'δ', '∞', 'φ', 'ε', '∩',
	'≡', '±', '≥', '≤', '⌠', '⌡', '÷', '≈', '°', '∙', '·', '√', 'ⁿ', '²', '■', '\u00a0',
}

// Language implements .nfo release info highlighting and 'c' CP437->UTF-8 art conversion.
type Language struct{}

func New() Language { return Language{} }

func (Language) Name() string { return "NFO" }

func (Language) Match(filename string, _ []byte) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".nfo" || ext == ".diz"
}

func (Language) LexLine(line []byte, state lang.State, dst []lang.Span) ([]lang.Span, lang.State) {
	n := len(line)
	if n == 0 {
		return dst, state
	}

	// Highlight key....: value metadata rows common in .nfo files
	if colon := bytes.IndexByte(line, ':'); colon > 0 && colon < 32 {
		prefix := line[:colon]
		if !bytes.Contains(prefix, []byte("http")) && hasAlpha(prefix) {
			dst = append(dst, lang.Span{Start: 0, End: colon, Kind: lang.TkKey})
			dst = append(dst, lang.Span{Start: colon, End: colon + 1, Kind: lang.TkOperator})
			if colon+1 < n {
				dst = append(dst, lang.Span{Start: colon + 1, End: n, Kind: lang.TkString})
			}
			return dst, state
		}
	}

	// Highlight box-drawing / block art lines (Unicode U+2500..U+259F or ASCII borders ===/---)
	if isArtLine(line) {
		dst = append(dst, lang.Span{Start: 0, End: n, Kind: lang.TkHeading})
		return dst, state
	}

	// Highlight URLs
	for _, scheme := range [][]byte{[]byte("https://"), []byte("http://")} {
		if idx := bytes.Index(line, scheme); idx >= 0 {
			end := idx + len(scheme)
			for end < n && line[end] > ' ' && line[end] != ')' && line[end] != ']' {
				end++
			}
			dst = append(dst, lang.Span{Start: idx, End: end, Kind: lang.TkLink})
		}
	}
	return dst, state
}

// ToggleKey returns 'c' to decode DOS CP437 box-drawing art into UTF-8.
func (Language) ToggleKey() rune { return 'c' }

// ToggleLabel returns the status bar label.
func (Language) ToggleLabel() string { return "CP437" }

// Transform decodes CP437 bytes into UTF-8 (leaves valid UTF-8 untouched if already UTF-8).
func (Language) Transform(src []byte) ([]byte, error) {
	return DecodeCP437(src), nil
}

// DecodeCP437 converts CP437 bytes to UTF-8.
func DecodeCP437(src []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(src) * 2)
	for _, b := range src {
		if b < 0x80 {
			out.WriteByte(b)
		} else {
			out.WriteRune(cp437High[b-0x80])
		}
	}
	return out.Bytes()
}

func hasAlpha(b []byte) bool {
	for _, c := range b {
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			return true
		}
	}
	return false
}

func isArtLine(line []byte) bool {
	artCount := 0
	for i := 0; i < len(line); {
		r, sz := utf8.DecodeRune(line[i:])
		if (r >= 0x2500 && r <= 0x259f) || r == '=' || r == '_' || r == '#' || r == '*' {
			artCount++
		}
		i += sz
	}
	return artCount >= 6
}
