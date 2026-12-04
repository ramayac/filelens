package html

import (
	"bytes"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
)

const (
	stNormal  lang.State = 0
	stComment lang.State = 1
)

// Language implements HTML/XML syntax highlighting and href/src link discovery.
type Language struct{}

func New() Language { return Language{} }

func (Language) Name() string { return "HTML" }

func (Language) Match(filename string, _ []byte) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".html" || ext == ".htm" || ext == ".xml" || ext == ".svg" || ext == ".xhtml"
}

func (Language) LexLine(line []byte, state lang.State, dst []lang.Span) ([]lang.Span, lang.State) {
	n := len(line)
	i := 0
	for i < n {
		if state == stComment {
			end := bytes.Index(line[i:], []byte("-->"))
			if end < 0 {
				dst = append(dst, lang.Span{Start: i, End: n, Kind: lang.TkComment})
				return dst, stComment
			}
			dst = append(dst, lang.Span{Start: i, End: i + end + 3, Kind: lang.TkComment})
			i += end + 3
			state = stNormal
			continue
		}

		if line[i] == '<' {
			if i+4 <= n && string(line[i:i+4]) == "<!--" {
				start := i
				i += 4
				end := bytes.Index(line[i:], []byte("-->"))
				if end < 0 {
					dst = append(dst, lang.Span{Start: start, End: n, Kind: lang.TkComment})
					return dst, stComment
				}
				dst = append(dst, lang.Span{Start: start, End: i + end + 3, Kind: lang.TkComment})
				i += end + 3
				continue
			}

			// Tag name
			start := i
			i++
			if i < n && (line[i] == '/' || line[i] == '!' || line[i] == '?') {
				i++
			}
			for i < n && line[i] != ' ' && line[i] != '\t' && line[i] != '>' && line[i] != '/' {
				i++
			}
			dst = append(dst, lang.Span{Start: start, End: i, Kind: lang.TkTag})

			// Attributes inside tag
			for i < n && line[i] != '>' {
				if line[i] == ' ' || line[i] == '\t' {
					i++
					continue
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
					continue
				}
				if line[i] == '=' || line[i] == '/' {
					dst = append(dst, lang.Span{Start: i, End: i + 1, Kind: lang.TkOperator})
					i++
					continue
				}
				// Attribute name
				aStart := i
				for i < n && line[i] != '=' && line[i] != ' ' && line[i] != '\t' && line[i] != '>' && line[i] != '/' {
					i++
				}
				dst = append(dst, lang.Span{Start: aStart, End: i, Kind: lang.TkAttr})
			}
			if i < n && line[i] == '>' {
				dst = append(dst, lang.Span{Start: i, End: i + 1, Kind: lang.TkTag})
				i++
			}
			continue
		}

		// HTML entity &amp;
		if line[i] == '&' {
			semi := bytes.IndexByte(line[i+1:], ';')
			if semi > 0 && semi < 12 {
				dst = append(dst, lang.Span{Start: i, End: i + 1 + semi + 1, Kind: lang.TkNumber})
				i += semi + 2
				continue
			}
		}

		i++
	}
	return dst, state
}

// FindLinks extracts href="..." and src="..." attribute targets.
func (Language) FindLinks(line []byte, lineNum int) []lang.Link {
	var links []lang.Link
	lower := bytes.ToLower(line)
	for _, attr := range [][]byte{[]byte("href="), []byte("src=")} {
		offset := 0
		for offset < len(lower) {
			idx := bytes.Index(lower[offset:], attr)
			if idx < 0 {
				break
			}
			valStart := offset + idx + len(attr)
			if valStart >= len(line) {
				break
			}
			q := line[valStart]
			if q != '"' && q != '\'' {
				offset = valStart
				continue
			}
			valStart++
			endRel := bytes.IndexByte(line[valStart:], q)
			if endRel <= 0 {
				offset = valStart
				continue
			}
			target := strings.TrimSpace(string(line[valStart : valStart+endRel]))
			if target != "" {
				ext := strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "mailto:")
				links = append(links, lang.Link{
					Line:     lineNum,
					Start:    valStart,
					End:      valStart + endRel,
					Label:    target,
					Target:   target,
					External: ext,
				})
			}
			offset = valStart + endRel + 1
		}
	}
	return links
}
