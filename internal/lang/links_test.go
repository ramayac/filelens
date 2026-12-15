package lang

import "testing"

func TestIsMarkdownPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"README.md", true},
		{"docs/GUIDE.MD", true},
		{"notes.markdown", true},
		{"page.mdx", true},
		{"notes:2026.md", true},
		{"diagram.mmd", false},
		{"script.sh", false},
		{"Makefile", false},
		{"docs.v1", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsMarkdownPath(tc.path); got != tc.want {
			t.Errorf("IsMarkdownPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestHasURIScheme(t *testing.T) {
	cases := []struct {
		target string
		want   bool
	}{
		{"https://example.com", true},
		{"http://example.com/a", true},
		{"HTTP://EXAMPLE.COM", true},
		{"file:///etc/passwd", true},
		{"ftp://host/file", true},
		{"custom+scheme://foo", true},
		{"mailto:user@example.com", true},
		{"MAILTO:user@example.com", true},
		{"javascript:alert(1)", true},
		{"data:text/plain;base64,SGk=", true},
		{"tel:+123456789", true},
		{"notes:2026.md", false},
		{"dir/sub:1.md", false},
		{"guide.md", false},
		{"#heading", false},
		{":leading.md", false},
		{"123://bad", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := HasURIScheme(tc.target); got != tc.want {
			t.Errorf("HasURIScheme(%q) = %v, want %v", tc.target, got, tc.want)
		}
	}
}
