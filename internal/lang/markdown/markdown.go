package markdown

import (
	"bytes"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/lang"
)

const (
	stNormal lang.State = 0
	stFence  lang.State = 1
)

// Language implements Markdown syntax highlighting and link/image discovery.
type Language struct{}

func New() Language { return Language{} }

func (Language) Name() string { return "Markdown" }

func (Language) Match(filename string, _ []byte) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".md" || ext == ".markdown" || ext == ".mdx" || ext == ".mmd" || ext == ".mermaid"
}

func (Language) LexLine(line []byte, state lang.State, dst []lang.Span) ([]lang.Span, lang.State) {
	trimmed := bytes.TrimLeft(line, " \t")
	if bytes.HasPrefix(trimmed, []byte("```")) || bytes.HasPrefix(trimmed, []byte("~~~")) {
		dst = append(dst, lang.Span{Start: 0, End: len(line), Kind: lang.TkDirective})
		if state == stFence {
			return dst, stNormal
		}
		return dst, stFence
	}

	if state == stFence {
		dst = append(dst, lang.Span{Start: 0, End: len(line), Kind: lang.TkString})
		return dst, stFence
	}

	// Headings
	if bytes.HasPrefix(trimmed, []byte("#")) {
		dst = append(dst, lang.Span{Start: 0, End: len(line), Kind: lang.TkHeading})
		return dst, stNormal
	}

	// Blockquotes
	if bytes.HasPrefix(trimmed, []byte(">")) {
		dst = append(dst, lang.Span{Start: 0, End: len(line), Kind: lang.TkComment})
		return dst, stNormal
	}

	n := len(line)
	i := 0
	for i < n {
		// Inline code
		if line[i] == '`' {
			start := i
			i++
			end := bytes.IndexByte(line[i:], '`')
			if end >= 0 {
				dst = append(dst, lang.Span{Start: start, End: i + end + 1, Kind: lang.TkString})
				i += end + 1
				continue
			}
			continue
		}
		// Links [label](target) or ![alt](target)
		if line[i] == '[' {
			closeBracket := bytes.IndexByte(line[i+1:], ']')
			if closeBracket >= 0 {
				cbPos := i + 1 + closeBracket
				if cbPos+1 < n && line[cbPos+1] == '(' {
					closeParen := bytes.IndexByte(line[cbPos+2:], ')')
					if closeParen >= 0 {
						endPos := cbPos + 2 + closeParen + 1
						dst = append(dst, lang.Span{Start: i, End: endPos, Kind: lang.TkLink})
						i = endPos
						continue
					}
				}
			}
		}
		// Bold **text**
		if line[i] == '*' && i+1 < n && line[i+1] == '*' {
			start := i
			end := bytes.Index(line[i+2:], []byte("**"))
			if end >= 0 {
				dst = append(dst, lang.Span{Start: start, End: i + 2 + end + 2, Kind: lang.TkKeyword})
				i += 2 + end + 2
				continue
			}
		}
		i++
	}
	return dst, stNormal
}

// FindLinks extracts Markdown [label](target) and ![alt](img.png) links.
func (Language) FindLinks(line []byte, lineNum int) []lang.Link {
	var links []lang.Link
	n := len(line)
	for i := 0; i < n; i++ {
		if line[i] != '[' {
			continue
		}
		cb := bytes.IndexByte(line[i+1:], ']')
		if cb < 0 {
			continue
		}
		cbPos := i + 1 + cb
		if cbPos+1 >= n || line[cbPos+1] != '(' {
			continue
		}
		cp := bytes.IndexByte(line[cbPos+2:], ')')
		if cp < 0 {
			continue
		}
		target := strings.TrimSpace(string(line[cbPos+2 : cbPos+2+cp]))
		if target == "" {
			i = cbPos + 2 + cp
			continue
		}
		// Strip optional markdown title: (path "title")
		if sp := strings.IndexByte(target, ' '); sp > 0 {
			target = target[:sp]
		}
		label := string(line[i+1 : cbPos])
		ext := strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "mailto:")
		links = append(links, lang.Link{
			Line:     lineNum,
			Start:    i,
			End:      cbPos + 2 + cp + 1,
			Label:    label,
			Target:   target,
			External: ext,
		})
		i = cbPos + 2 + cp
	}
	return links
}

// ToggleKey returns 'v' to toggle inline Unicode Mermaid diagram rendering.
func (Language) ToggleKey() rune { return 'v' }

// ToggleLabel returns the status bar label when Mermaid rendering is active.
func (Language) ToggleLabel() string { return "mermaid" }

// Transform renders ```mermaid blocks (or standalone Mermaid diagrams) into Unicode box art.
func (Language) Transform(src []byte) ([]byte, error) {
	if bytes.Contains(src, []byte("```mermaid")) || bytes.Contains(src, []byte("~~~mermaid")) {
		return RenderMermaidBlocks(src), nil
	}
	// Standalone .mmd / .mermaid file
	if rendered, ok := RenderMermaid(string(src)); ok {
		return []byte(rendered + "\n"), nil
	}
	return src, nil
}
