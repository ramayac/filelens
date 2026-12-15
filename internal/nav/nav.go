package nav

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/lang"
)

// BrowseAction describes how an interactive viewer (image, audio, archive, PDF visual) exited.
type BrowseAction uint8

const (
	BrowseQuit BrowseAction = iota
	BrowsePrevSibling
	BrowseNextSibling
	BrowseParentDir
	BrowseSwitchToText
)

// Frame records a navigation position on the history stack.
type Frame struct {
	Path    string
	TopLine int
}

// History implements a back/forward navigation stack (Ctrl-O / Ctrl-I).
type History struct {
	back    []Frame
	forward []Frame
}

// CanBack reports whether there is a previous frame on the back stack.
func (h *History) CanBack() bool { return len(h.back) > 0 }

// CanForward reports whether there is a frame on the forward stack.
func (h *History) CanForward() bool { return len(h.forward) > 0 }

// Push records the current frame before jumping to a new destination.
func (h *History) Push(f Frame) {
	h.back = append(h.back, f)
	h.forward = h.forward[:0]
}

// Back pops the previous frame and pushes current onto the forward stack.
func (h *History) Back(current Frame) (Frame, bool) {
	if len(h.back) == 0 {
		return Frame{}, false
	}
	last := h.back[len(h.back)-1]
	h.back = h.back[:len(h.back)-1]
	h.forward = append(h.forward, current)
	return last, true
}

// Forward pops the next frame and pushes current onto the back stack.
func (h *History) Forward(current Frame) (Frame, bool) {
	if len(h.forward) == 0 {
		return Frame{}, false
	}
	next := h.forward[len(h.forward)-1]
	h.forward = h.forward[:len(h.forward)-1]
	h.back = append(h.back, current)
	return next, true
}

// ResolvedTarget is the resolved local destination of a Link.
type ResolvedTarget struct {
	Path   string // resolved file path on disk (empty if same-file anchor)
	Anchor string // optional Markdown #heading slug
}

// IsMarkdownPath reports whether path has a Markdown file extension.
func IsMarkdownPath(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".md" || ext == ".markdown" || ext == ".mdx"
}

// HasURIScheme reports whether target starts with a URI scheme such as
// http://, https://, mailto:, file://, or javascript:.
func HasURIScheme(target string) bool {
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

// ResolveLink resolves Markdown, HTML, and Go import links relative to currentPath.
// When currentPath is a Markdown file, resolution is strictly limited to same-file
// #heading anchors, local regular Markdown files (.md/.markdown/.mdx), and
// directories containing README.md.
func ResolveLink(currentPath string, link lang.Link) (ResolvedTarget, bool) {
	if link.External || link.Target == "" {
		return ResolvedTarget{}, false
	}

	mdSource := IsMarkdownPath(currentPath)

	// Go import path: "go:module/pkg" (not allowed from Markdown files)
	if strings.HasPrefix(link.Target, "go:") {
		if mdSource {
			return ResolvedTarget{}, false
		}
		pkg := strings.TrimPrefix(link.Target, "go:")
		if p, ok := resolveGoImport(currentPath, pkg); ok {
			return ResolvedTarget{Path: p}, true
		}
		return ResolvedTarget{}, false
	}

	// Reject any URI scheme (http:, https:, mailto:, file:, javascript:, etc.)
	if HasURIScheme(link.Target) {
		return ResolvedTarget{}, false
	}

	// Same-file anchor: "#heading"
	if strings.HasPrefix(link.Target, "#") {
		return ResolvedTarget{Path: currentPath, Anchor: strings.TrimPrefix(link.Target, "#")}, true
	}

	targetPath := link.Target
	anchor := ""
	if hash := strings.IndexByte(targetPath, '#'); hash >= 0 {
		anchor = targetPath[hash+1:]
		targetPath = targetPath[:hash]
	}
	if unescaped, err := url.PathUnescape(targetPath); err == nil {
		targetPath = unescaped
	}
	if targetPath == "" {
		return ResolvedTarget{}, false
	}

	if !filepath.IsAbs(targetPath) {
		baseDir := filepath.Dir(currentPath)
		targetPath = filepath.Join(baseDir, targetPath)
	}
	targetPath = filepath.Clean(targetPath)

	fi, err := os.Stat(targetPath)
	if err != nil {
		return ResolvedTarget{}, false
	}
	if fi.IsDir() {
		candidates := []string{"README.md", "index.html", "main.go"}
		if mdSource {
			candidates = []string{"README.md"}
		}
		for _, candidate := range candidates {
			c := filepath.Join(targetPath, candidate)
			if cfi, err := os.Stat(c); err == nil && cfi.Mode().IsRegular() {
				return ResolvedTarget{Path: c, Anchor: anchor}, true
			}
		}
		return ResolvedTarget{}, false
	}
	if !fi.Mode().IsRegular() {
		return ResolvedTarget{}, false
	}
	if mdSource && !IsMarkdownPath(targetPath) {
		return ResolvedTarget{}, false
	}
	return ResolvedTarget{Path: targetPath, Anchor: anchor}, true
}

func resolveGoImport(currentPath, pkg string) (string, bool) {
	// 1. Walk upward from currentPath to find go.mod
	dir := filepath.Dir(currentPath)
	for {
		modFile := filepath.Join(dir, "go.mod")
		if raw, err := os.ReadFile(modFile); err == nil {
			modPath := parseModulePath(string(raw))
			if modPath != "" && (pkg == modPath || strings.HasPrefix(pkg, modPath+"/")) {
				rel := strings.TrimPrefix(pkg, modPath)
				rel = strings.TrimPrefix(rel, "/")
				pkgDir := filepath.Join(dir, rel)
				if f, ok := pickGoFile(pkgDir); ok {
					return f, true
				}
			}
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	// 2. Fallback: $GOROOT/src/<pkg>
	goroot := os.Getenv("GOROOT")
	if goroot == "" {
		goroot = runtime.GOROOT()
	}
	if goroot != "" {
		pkgDir := filepath.Join(goroot, "src", pkg)
		if f, ok := pickGoFile(pkgDir); ok {
			return f, true
		}
	}
	return "", false
}

func parseModulePath(goMod string) string {
	for _, line := range strings.Split(goMod, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module "))
		}
	}
	return ""
}

func pickGoFile(dir string) (string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	var candidates []string
	base := filepath.Base(dir) + ".go"
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		if e.Name() == base || e.Name() == "doc.go" {
			return filepath.Join(dir, e.Name()), true
		}
		candidates = append(candidates, e.Name())
	}
	if len(candidates) == 0 {
		return "", false
	}
	sort.Strings(candidates)
	return filepath.Join(dir, candidates[0]), true
}

// FindHeadingLine locates the 0-based line number of a Markdown heading matching anchor slug.
func FindHeadingLine(buf *buffer.Buffer, anchor string) int {
	want := slugify(anchor)
	if want == "" {
		return 0
	}
	n := buf.LineCount()
	for i := 0; i < n; i++ {
		line := strings.TrimSpace(string(buf.Line(i)))
		if !strings.HasPrefix(line, "#") {
			continue
		}
		title := strings.TrimSpace(strings.TrimLeft(line, "#"))
		if slugify(title) == want {
			return i
		}
	}
	return 0
}

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	prevDash := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
			prevDash = false
		} else if c == ' ' || c == '-' || c == '_' {
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	return strings.TrimRight(b.String(), "-")
}
