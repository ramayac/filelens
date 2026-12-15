package lang

import (
	"path/filepath"
	"strings"
)

// IsMarkdownPath reports whether path has a Markdown file extension
// (.md, .markdown, or .mdx).
func IsMarkdownPath(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".md" || ext == ".markdown" || ext == ".mdx"
}

// HasURIScheme reports whether target starts with a URI scheme.
// It matches any RFC 3986 scheme followed by "://" (such as http://, https://,
// file://, ftp://) as well as known single-colon schemes (mailto:, javascript:,
// data:, tel:, vbscript:), so local filenames containing a colon (for example
// "notes:2026.md") are not misclassified as URLs.
func HasURIScheme(target string) bool {
	colon := strings.IndexByte(target, ':')
	if colon <= 0 {
		return false
	}
	for i := range colon {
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
	if strings.HasPrefix(target[colon:], "://") {
		return true
	}
	switch strings.ToLower(target[:colon]) {
	case "mailto", "javascript", "data", "tel", "vbscript":
		return true
	default:
		return false
	}
}
