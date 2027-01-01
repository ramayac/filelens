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
	"github.com/ramayac/filelens/internal/term"
)

// BrowseAction describes how an interactive viewer (image, audio, archive, PDF visual) exited.
type BrowseAction uint8

const (
	BrowseQuit BrowseAction = iota
	BrowsePrevSibling
	BrowseNextSibling
	BrowseParentDir
	BrowsePrevFile
	BrowseNextFile
	BrowseSwitchToText
	BrowseOpenPlugins
)

// MatchBrowseKey handles shared quit, sibling, parent-folder, and multi-file navigation shortcuts.
func MatchBrowseKey(ev term.KeyEvent, browse, multiFile, upIsParent bool) (BrowseAction, bool) {
	switch ev.Kind {
	case term.KeyCtrlC, term.KeyEsc:
		return BrowseQuit, true
	case term.KeyLeft:
		if browse {
			return BrowsePrevSibling, true
		}
	case term.KeyRight:
		if browse {
			return BrowseNextSibling, true
		}
	case term.KeyHome:
		if browse {
			return BrowseParentDir, true
		}
		return BrowseQuit, true
	case term.KeyUp:
		if upIsParent && browse {
			return BrowseParentDir, true
		}
	case term.KeyRune:
		switch ev.Rune {
		case 'q':
			return BrowseQuit, true
		case 'u':
			if browse {
				return BrowseParentDir, true
			}
		case '{':
			if multiFile {
				return BrowsePrevFile, true
			}
		case '}':
			if multiFile {
				return BrowseNextFile, true
			}
		case 'P':
			return BrowseOpenPlugins, true
		}
	}
	return BrowseQuit, false
}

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

// ResolveStatus classifies the outcome of resolving a local link.
type ResolveStatus uint8

const (
	ResolveOK ResolveStatus = iota
	ResolveNotFound
	ResolveBlockedNonMD
	ResolveBlockedSymlink
	ResolveBlockedScheme
)

// Resolve resolves a link relative to currentPath and returns a typed ResolveStatus
// explaining why resolution succeeded or was rejected.
// When currentPath is a Markdown file, resolution is strictly limited to same-file
// #heading anchors, local regular Markdown files (.md/.markdown/.mdx), and
// directories containing README.md.
func Resolve(currentPath string, link lang.Link) (ResolvedTarget, ResolveStatus) {
	if link.External || link.Target == "" {
		return ResolvedTarget{}, ResolveBlockedScheme
	}

	mdSource := lang.IsMarkdownPath(currentPath)

	// Go import path: "go:module/pkg" (not allowed from Markdown files)
	if pkg, ok := strings.CutPrefix(link.Target, "go:"); ok {
		if mdSource {
			return ResolvedTarget{}, ResolveBlockedScheme
		}
		if p, found := resolveGoImport(currentPath, pkg); found {
			return ResolvedTarget{Path: p}, ResolveOK
		}
		return ResolvedTarget{}, ResolveNotFound
	}

	// Reject any URI scheme (http://, https://, mailto:, file://, javascript:, etc.)
	if lang.HasURIScheme(link.Target) {
		return ResolvedTarget{}, ResolveBlockedScheme
	}

	// Same-file anchor: "#heading"
	if anc, ok := strings.CutPrefix(link.Target, "#"); ok {
		if strings.TrimSpace(anc) == "" {
			return ResolvedTarget{}, ResolveNotFound
		}
		return ResolvedTarget{Path: currentPath, Anchor: anc}, ResolveOK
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

	if !filepath.IsAbs(targetPath) {
		baseDir := filepath.Dir(currentPath)
		targetPath = filepath.Join(baseDir, targetPath)
	}
	targetPath = filepath.Clean(targetPath)

	fi, err := os.Stat(targetPath)
	if err != nil {
		return ResolvedTarget{}, ResolveNotFound
	}
	if fi.IsDir() {
		candidates := []string{"README.md", "index.html", "main.go"}
		if mdSource {
			candidates = []string{"README.md"}
		}
		for _, candidate := range candidates {
			c := filepath.Join(targetPath, candidate)
			if st := checkFileTarget(c, mdSource); st == ResolveOK {
				return ResolvedTarget{Path: c, Anchor: anchor}, ResolveOK
			} else if st == ResolveBlockedSymlink {
				return ResolvedTarget{}, ResolveBlockedSymlink
			}
		}
		return ResolvedTarget{}, ResolveNotFound
	}
	if st := checkFileTarget(targetPath, mdSource); st != ResolveOK {
		return ResolvedTarget{}, st
	}
	return ResolvedTarget{Path: targetPath, Anchor: anchor}, ResolveOK
}

// checkFileTarget verifies targetPath is a regular file and, for Markdown sources,
// that both targetPath and its symlink-resolved real path are Markdown files.
func checkFileTarget(targetPath string, mdSource bool) ResolveStatus {
	lfi, err := os.Lstat(targetPath)
	if err != nil {
		return ResolveNotFound
	}
	isSymlink := lfi.Mode()&os.ModeSymlink != 0

	fi, err := os.Stat(targetPath)
	if err != nil {
		return ResolveNotFound
	}
	if !fi.Mode().IsRegular() {
		if isSymlink {
			return ResolveBlockedSymlink
		}
		return ResolveBlockedNonMD
	}

	if !mdSource {
		return ResolveOK
	}

	if isSymlink {
		realPath, err := filepath.EvalSymlinks(targetPath)
		if err != nil || !lang.IsMarkdownPath(realPath) {
			return ResolveBlockedSymlink
		}
	}
	if !lang.IsMarkdownPath(targetPath) {
		return ResolveBlockedNonMD
	}
	return ResolveOK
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
