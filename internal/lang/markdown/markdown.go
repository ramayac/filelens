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

// FindLinks extracts Markdown [label](target), ![alt](target), <https://...> autolinks,
// and [[wikilink]] references while skipping inline code spans.
func (Language) FindLinks(line []byte, lineNum int) []lang.Link {
	var links []lang.Link
	n := len(line)
	for i := 0; i < n; i++ {
		// Skip inline code spans (`...`).
		if line[i] == '`' {
			end := bytes.IndexByte(line[i+1:], '`')
			if end >= 0 {
				i += end + 1
			}
			continue
		}

		// Autolinks: <https://...>, <http://...>, <mailto:...>
		if line[i] == '<' {
			closeAngle := bytes.IndexByte(line[i+1:], '>')
			if closeAngle > 0 {
				inner := strings.TrimSpace(string(line[i+1 : i+1+closeAngle]))
				if hasURIScheme(inner) && !strings.ContainsAny(inner, " \t") {
					links = append(links, lang.Link{
						Line:     lineNum,
						Start:    i,
						End:      i + 1 + closeAngle + 1,
						Label:    inner,
						Target:   inner,
						External: true,
					})
					i += closeAngle + 1
					continue
				}
			}
		}

		// Wikilinks: [[page]], [[page|alias]], [[page#heading]], [[page#heading|alias]]
		if line[i] == '[' && i+1 < n && line[i+1] == '[' {
			closeWiki := bytes.Index(line[i+2:], []byte("]]"))
			if closeWiki > 0 {
				raw := strings.TrimSpace(string(line[i+2 : i+2+closeWiki]))
				if raw != "" {
					targetPart := raw
					label := raw
					if bar := strings.IndexByte(raw, '|'); bar >= 0 {
						targetPart = strings.TrimSpace(raw[:bar])
						label = strings.TrimSpace(raw[bar+1:])
					}
					if targetPart != "" {
						target := normalizeWikiTarget(targetPart)
						links = append(links, lang.Link{
							Line:     lineNum,
							Start:    i,
							End:      i + 2 + closeWiki + 2,
							Label:    label,
							Target:   target,
							External: hasURIScheme(target),
						})
					}
				}
				i += closeWiki + 3
				continue
			}
		}

		// Standard Markdown links [label](target) and images ![alt](target).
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
		cp := findClosingParen(line[cbPos+2:])
		if cp < 0 {
			continue
		}
		rawTarget := strings.TrimSpace(string(line[cbPos+2 : cbPos+2+cp]))
		if rawTarget == "" {
			i = cbPos + 2 + cp
			continue
		}
		target := parseMarkdownTarget(rawTarget)
		if target == "" {
			i = cbPos + 2 + cp
			continue
		}
		label := string(line[i+1 : cbPos])
		links = append(links, lang.Link{
			Line:     lineNum,
			Start:    i,
			End:      cbPos + 2 + cp + 1,
			Label:    label,
			Target:   target,
			External: hasURIScheme(target),
		})
		i = cbPos + 2 + cp
	}
	return links
}

func findClosingParen(b []byte) int {
	depth := 0
	for i, c := range b {
		switch c {
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return -1
}

func parseMarkdownTarget(raw string) string {
	// Angle-bracket destination: (<path with spaces.md> "optional title")
	if strings.HasPrefix(raw, "<") {
		if end := strings.IndexByte(raw[1:], '>'); end >= 0 {
			return strings.TrimSpace(raw[1 : 1+end])
		}
	}
	// Strip optional markdown title: (path "title")
	if sp := strings.IndexAny(raw, " \t"); sp > 0 {
		return raw[:sp]
	}
	return raw
}

func normalizeWikiTarget(raw string) string {
	if strings.HasPrefix(raw, "#") || hasURIScheme(raw) {
		return raw
	}
	pathPart := raw
	anchor := ""
	if hash := strings.IndexByte(raw, '#'); hash >= 0 {
		pathPart = strings.TrimSpace(raw[:hash])
		anchor = raw[hash:]
	}
	if pathPart == "" {
		return anchor
	}
	if filepath.Ext(pathPart) == "" {
		pathPart += ".md"
	}
	return pathPart + anchor
}

func hasURIScheme(target string) bool {
	colon := strings.IndexByte(target, ':')
	if colon <= 0 {
		return false
	}
	for i := 0; i < colon; i++ {
		c := target[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isAlpha {
			return false
		}
		if !isAlpha && !isDigit && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	return true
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
