package m3u

import (
	"bytes"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
)

// Language implements .m3u / .m3u8 playlist highlighting and track LinkFinder navigation.
type Language struct{}

func New() Language { return Language{} }

func (Language) Name() string { return "M3U Playlist" }

func (Language) Match(filename string, firstLine []byte) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == ".m3u" || ext == ".m3u8" {
		return true
	}
	return bytes.HasPrefix(bytes.TrimSpace(firstLine), []byte("#EXTM3U"))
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

	// Extended M3U directives (#EXTM3U, #EXTINF:123,Artist - Track, #EXT-X-...)
	if bytes.HasPrefix(trimmed, []byte("#EXT")) {
		colon := bytes.IndexByte(line, ':')
		if colon < 0 {
			dst = append(dst, lang.Span{Start: 0, End: n, Kind: lang.TkDirective})
			return dst, state
		}
		dst = append(dst, lang.Span{Start: 0, End: colon, Kind: lang.TkDirective})
		dst = append(dst, lang.Span{Start: colon, End: colon + 1, Kind: lang.TkOperator})
		comma := bytes.IndexByte(line[colon+1:], ',')
		if comma >= 0 {
			cPos := colon + 1 + comma
			dst = append(dst, lang.Span{Start: colon + 1, End: cPos, Kind: lang.TkNumber})
			dst = append(dst, lang.Span{Start: cPos, End: cPos + 1, Kind: lang.TkOperator})
			if cPos+1 < n {
				dst = append(dst, lang.Span{Start: cPos + 1, End: n, Kind: lang.TkHeading})
			}
		} else {
			dst = append(dst, lang.Span{Start: colon + 1, End: n, Kind: lang.TkAttr})
		}
		return dst, state
	}

	// Plain comment
	if trimmed[0] == '#' {
		dst = append(dst, lang.Span{Start: 0, End: n, Kind: lang.TkComment})
		return dst, state
	}

	// Track path or stream URL
	dst = append(dst, lang.Span{Start: 0, End: n, Kind: lang.TkLink})
	return dst, state
}

// FindLinks makes playlist track paths navigable via Tab/Enter (opens MP3/FLAC cards directly).
func (Language) FindLinks(line []byte, lineNum int) []lang.Link {
	trimmed := strings.TrimSpace(string(line))
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return nil
	}
	ext := strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") || strings.HasPrefix(trimmed, "rtsp://")
	return []lang.Link{{
		Line:     lineNum,
		Start:    0,
		End:      len(line),
		Label:    trimmed,
		Target:   trimmed,
		External: ext,
	}}
}
