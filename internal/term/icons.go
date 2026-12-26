package term

import (
	"os"
	"path/filepath"
	"strings"
)

// IsModernTerminal reports whether the current terminal supports modern
// capabilities such as Kitty Graphics Protocol and Nerd Font glyphs.
func IsModernTerminal() bool {
	if os.Getenv("KITTY_WINDOW_ID") != "" {
		return true
	}
	t := os.Getenv("TERM")
	tp := os.Getenv("TERM_PROGRAM")
	return t == "xterm-ghostty" || t == "xterm-kitty" || tp == "ghostty" || tp == "WezTerm"
}

// ResolveIconMode resolves "auto", "nerd", "unicode", or "none" into a concrete mode
// ("nerd", "unicode", or "none"). Always returns "none" when noColor is true.
func ResolveIconMode(mode string, noColor bool) string {
	if noColor {
		return "none"
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "none":
		return "none"
	case "nerd":
		return "nerd"
	case "unicode":
		return "unicode"
	default:
		if IsModernTerminal() {
			return "nerd"
		}
		return "unicode"
	}
}

// FileIcon returns a display icon prefix (including trailing space) for a directory
// or file entry, or "" when resolvedMode is "none".
func FileIcon(name string, isDir, isSymlink bool, resolvedMode string) string {
	switch resolvedMode {
	case "nerd":
		return nerdIcon(name, isDir, isSymlink) + " "
	case "unicode":
		return unicodeIcon(name, isDir, isSymlink) + " "
	default:
		return ""
	}
}

// FileCategory groups file extensions into semantic display categories shared
// across Nerd/Unicode icons and directory browser colorization.
type FileCategory uint8

const (
	CatDefault FileCategory = iota
	CatArchive
	CatImage
	CatBook
	CatAudio
	CatConfig
)

// ClassifyFile classifies a filename by its lowercase extension into a shared FileCategory.
func ClassifyFile(name string) FileCategory {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".zip", ".iso", ".gz", ".tar", ".tgz", ".jar", ".whl", ".apk":
		return CatArchive
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic":
		return CatImage
	case ".pdf", ".epub":
		return CatBook
	case ".mp3", ".flac", ".m3u", ".m3u8":
		return CatAudio
	case ".spec", ".ini", ".conf", ".cfg", ".properties", ".toml", ".mk":
		return CatConfig
	default:
		return CatDefault
	}
}

func nerdIcon(name string, isDir, isSymlink bool) string {
	if isDir {
		return "\ue5ff" // folder
	}
	if isSymlink {
		return "\uf0c1" // link
	}
	base := strings.ToLower(filepath.Base(name))
	switch base {
	case "dockerfile", ".dockerignore":
		return "\uf308" // docker
	case "makefile", "gnumakefile":
		return "\ue673" // makefile
	case "go.mod", "go.sum":
		return "\ue627" // go
	}
	if strings.HasPrefix(base, "dockerfile.") {
		return "\uf308"
	}
	if strings.HasPrefix(base, ".env") {
		return "\uf013"
	}
	switch ClassifyFile(base) {
	case CatArchive:
		return "\uf410"
	case CatImage:
		return "\uf03e"
	case CatAudio:
		return "\uf001"
	case CatConfig:
		return "\uf013"
	}
	switch strings.ToLower(filepath.Ext(base)) {
	case ".go":
		return "\ue627"
	case ".py", ".pyi", ".pyw":
		return "\ue606"
	case ".java", ".pde":
		return "\ue738"
	case ".ts", ".tsx", ".mts", ".cts":
		return "\ue628"
	case ".js", ".jsx", ".mjs", ".cjs":
		return "\ue60c"
	case ".sh", ".bash", ".zsh", ".ksh", ".fish":
		return "\ue795"
	case ".nix":
		return "\uf313"
	case ".md", ".markdown", ".mdx":
		return "\ue609"
	case ".json", ".jsonl", ".ndjson":
		return "\ue60b"
	case ".yml", ".yaml":
		return "\ue6a8"
	case ".css", ".scss", ".less":
		return "\ue749"
	case ".html", ".htm", ".xml", ".svg", ".xhtml":
		return "\ue736"
	case ".csv", ".tsv":
		return "\uf1c3"
	case ".pdf":
		return "\ueaeb"
	case ".epub":
		return "\uf02d"
	case ".torrent":
		return "\uf019"
	default:
		return "\uf15b"
	}
}

func unicodeIcon(name string, isDir, isSymlink bool) string {
	if isDir {
		return "📁"
	}
	if isSymlink {
		return "🔗"
	}
	base := strings.ToLower(filepath.Base(name))
	if base == "makefile" || base == "dockerfile" || strings.HasPrefix(base, ".env") {
		return "⚙"
	}
	switch ClassifyFile(base) {
	case CatArchive:
		return "📦"
	case CatImage:
		return "🖼"
	case CatAudio:
		return "🎵"
	case CatBook:
		return "📕"
	case CatConfig:
		return "⚙"
	}
	switch strings.ToLower(filepath.Ext(base)) {
	case ".sh", ".bash", ".zsh", ".yml", ".yaml", ".nix":
		return "⚙"
	default:
		return "📄"
	}
}
