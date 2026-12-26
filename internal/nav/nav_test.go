package nav

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/term"
)

func TestHistoryBackForward(t *testing.T) {
	var h History
	h.Push(Frame{Path: "a.md", TopLine: 10})
	h.Push(Frame{Path: "b.md", TopLine: 20})

	prev, ok := h.Back(Frame{Path: "c.md", TopLine: 5})
	if !ok || prev.Path != "b.md" || prev.TopLine != 20 {
		t.Fatalf("unexpected Back: %+v %v", prev, ok)
	}
	if !h.CanBack() || !h.CanForward() {
		t.Errorf("expected CanBack=true and CanForward=true, got %v %v", h.CanBack(), h.CanForward())
	}
	next, ok := h.Forward(prev)
	if !ok || next.Path != "c.md" || next.TopLine != 5 {
		t.Fatalf("unexpected Forward: %+v %v", next, ok)
	}
}

func TestResolveMarkdownAndGoImports(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/demo\n"), 0o600)
	_ = os.MkdirAll(filepath.Join(dir, "pkg", "foo"), 0o755)
	fooFile := filepath.Join(dir, "pkg", "foo", "foo.go")
	_ = os.WriteFile(fooFile, []byte("package foo\n"), 0o600)

	docA := filepath.Join(dir, "a.md")
	docB := filepath.Join(dir, "b.md")
	_ = os.WriteFile(docA, []byte("# A\n"), 0o600)
	_ = os.WriteFile(docB, []byte("# Intro\n\n## Deep Dive\n"), 0o600)

	// Markdown relative + anchor
	res, st := Resolve(docA, lang.Link{Target: "b.md#deep-dive"})
	if st != ResolveOK || res.Path != docB || res.Anchor != "deep-dive" {
		t.Fatalf("unexpected md resolve: %+v %v", res, st)
	}

	buf := buffer.FromBytes("b.md", []byte("# Intro\n\n## Deep Dive\nhello\n"))
	if ln := FindHeadingLine(buf, "deep-dive"); ln != 2 {
		t.Errorf("FindHeadingLine: got %d, want 2", ln)
	}

	// Go module import resolution
	mainFile := filepath.Join(dir, "main.go")
	resGo, stGo := Resolve(mainFile, lang.Link{Target: "go:example.com/demo/pkg/foo"})
	if stGo != ResolveOK || resGo.Path != fooFile {
		t.Errorf("unexpected Go import resolve: %+v %v", resGo, stGo)
	}
}

func TestResolveMarkdownStrictPolicy(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile %s: %v", p, err)
		}
	}

	docA := filepath.Join(dir, "index.md")
	docSpace := filepath.Join(dir, "my doc.md")
	docMDX := filepath.Join(dir, "page.mdx")
	docUpper := filepath.Join(dir, "NOTES.MD")
	docColon := filepath.Join(dir, "notes:2026.md")
	nonMD := filepath.Join(dir, "script.sh")
	noExt := filepath.Join(dir, "Makefile")
	docsDir := filepath.Join(dir, "docs.v1")
	htmlDir := filepath.Join(dir, "web")
	badDir := filepath.Join(dir, "bad-dir")

	mustWrite(docA, "# Index\n")
	mustWrite(docSpace, "# Spaced\n")
	mustWrite(docMDX, "# MDX\n")
	mustWrite(docUpper, "# Upper\n")
	mustWrite(docColon, "# Colon\n")
	mustWrite(nonMD, "#!/bin/sh\n")
	mustWrite(noExt, "all:\n")
	mustWrite(filepath.Join(docsDir, "README.md"), "# Docs V1\n")
	mustWrite(filepath.Join(htmlDir, "index.html"), "<h1>Hi</h1>\n")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatalf("MkdirAll badDir: %v", err)
	}

	// Symlinks: valid .md -> .mdx symlink vs blocked .md -> .sh symlink
	goodSym := filepath.Join(dir, "alias.md")
	evilSym := filepath.Join(dir, "evil.md")
	evilReadme := filepath.Join(badDir, "README.md")
	if err := os.Symlink(docMDX, goodSym); err != nil {
		t.Fatalf("Symlink goodSym: %v", err)
	}
	if err := os.Symlink(nonMD, evilSym); err != nil {
		t.Fatalf("Symlink evilSym: %v", err)
	}
	if err := os.Symlink(nonMD, evilReadme); err != nil {
		t.Fatalf("Symlink evilReadme: %v", err)
	}

	// Allowed: URL-encoded .md, .mdx, uppercase .MD, colon filename, same-file anchor,
	// directory with dot in name containing README.md, and symlink to a Markdown file.
	allowed := []struct {
		target string
		want   string
		anchor string
	}{
		{"my%20doc.md", docSpace, ""},
		{"page.mdx", docMDX, ""},
		{"NOTES.MD", docUpper, ""},
		{"notes:2026.md", docColon, ""},
		{"#intro", docA, "intro"},
		{"docs.v1", filepath.Join(docsDir, "README.md"), ""},
		{"alias.md", goodSym, ""},
	}
	for _, tc := range allowed {
		res, status := Resolve(docA, lang.Link{Target: tc.target})
		if status != ResolveOK || res.Path != tc.want || res.Anchor != tc.anchor {
			t.Errorf("Resolve(%q) = (%+v, %v), want (%q, %q, ResolveOK)", tc.target, res, status, tc.want, tc.anchor)
		}
	}

	// Rejected with exact typed statuses.
	rejected := []struct {
		link   lang.Link
		status ResolveStatus
	}{
		{lang.Link{Target: "script.sh"}, ResolveBlockedNonMD},
		{lang.Link{Target: "Makefile"}, ResolveBlockedNonMD},
		{lang.Link{Target: "evil.md"}, ResolveBlockedSymlink},
		{lang.Link{Target: "bad-dir"}, ResolveBlockedSymlink},
		{lang.Link{Target: "web"}, ResolveNotFound},
		{lang.Link{Target: "missing.md"}, ResolveNotFound},
		{lang.Link{Target: "#"}, ResolveNotFound},
		{lang.Link{Target: "https://example.com", External: true}, ResolveBlockedScheme},
		{lang.Link{Target: "http://example.com"}, ResolveBlockedScheme},
		{lang.Link{Target: "mailto:user@example.com"}, ResolveBlockedScheme},
		{lang.Link{Target: "file:///etc/passwd"}, ResolveBlockedScheme},
		{lang.Link{Target: "javascript:alert(1)"}, ResolveBlockedScheme},
		{lang.Link{Target: "go:fmt"}, ResolveBlockedScheme},
	}
	for _, tc := range rejected {
		res, status := Resolve(docA, tc.link)
		if status != tc.status {
			t.Errorf("Resolve(%q) = (%+v, %v), want status %v", tc.link.Target, res, status, tc.status)
		}
	}
}

func TestMatchBrowseKeyMultiFile(t *testing.T) {
	if act, ok := MatchBrowseKey(term.KeyEvent{Kind: term.KeyRune, Rune: '}'}, false, true, false); !ok || act != BrowseNextFile {
		t.Errorf("expected BrowseNextFile when multiFile=true, got (%v, %v)", act, ok)
	}
	if act, ok := MatchBrowseKey(term.KeyEvent{Kind: term.KeyRune, Rune: '{'}, false, true, false); !ok || act != BrowsePrevFile {
		t.Errorf("expected BrowsePrevFile when multiFile=true, got (%v, %v)", act, ok)
	}
	if _, ok := MatchBrowseKey(term.KeyEvent{Kind: term.KeyRune, Rune: '}'}, false, false, false); ok {
		t.Error("did not expect } to match when multiFile=false")
	}
}
