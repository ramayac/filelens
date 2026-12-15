package nav

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/lang"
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
	res, ok := ResolveLink(docA, lang.Link{Target: "b.md#deep-dive"})
	if !ok || res.Path != docB || res.Anchor != "deep-dive" {
		t.Fatalf("unexpected md resolve: %+v %v", res, ok)
	}

	buf := buffer.FromBytes("b.md", []byte("# Intro\n\n## Deep Dive\nhello\n"))
	if ln := FindHeadingLine(buf, "deep-dive"); ln != 2 {
		t.Errorf("FindHeadingLine: got %d, want 2", ln)
	}

	// Go module import resolution
	mainFile := filepath.Join(dir, "main.go")
	resGo, ok := ResolveLink(mainFile, lang.Link{Target: "go:example.com/demo/pkg/foo"})
	if !ok || resGo.Path != fooFile {
		t.Errorf("unexpected Go import resolve: %+v %v", resGo, ok)
	}
}

func TestResolveMarkdownStrictPolicy(t *testing.T) {
	dir := t.TempDir()
	docA := filepath.Join(dir, "index.md")
	docSpace := filepath.Join(dir, "my doc.md")
	docMDX := filepath.Join(dir, "page.mdx")
	nonMD := filepath.Join(dir, "script.sh")
	noExt := filepath.Join(dir, "Makefile")
	docsDir := filepath.Join(dir, "docs")
	htmlDir := filepath.Join(dir, "web")

	_ = os.WriteFile(docA, []byte("# Index\n"), 0o600)
	_ = os.WriteFile(docSpace, []byte("# Spaced\n"), 0o600)
	_ = os.WriteFile(docMDX, []byte("# MDX\n"), 0o600)
	_ = os.WriteFile(nonMD, []byte("#!/bin/sh\n"), 0o600)
	_ = os.WriteFile(noExt, []byte("all:\n"), 0o600)
	_ = os.MkdirAll(docsDir, 0o755)
	_ = os.WriteFile(filepath.Join(docsDir, "README.md"), []byte("# Docs\n"), 0o600)
	_ = os.MkdirAll(htmlDir, 0o755)
	_ = os.WriteFile(filepath.Join(htmlDir, "index.html"), []byte("<h1>Hi</h1>\n"), 0o600)

	// Allowed: URL-encoded .md, .mdx, same-file anchor, directory with README.md
	if res, ok := ResolveLink(docA, lang.Link{Target: "my%20doc.md"}); !ok || res.Path != docSpace {
		t.Errorf("expected URL-encoded md to resolve, got %+v %v", res, ok)
	}
	if res, ok := ResolveLink(docA, lang.Link{Target: "page.mdx"}); !ok || res.Path != docMDX {
		t.Errorf("expected .mdx to resolve, got %+v %v", res, ok)
	}
	if res, ok := ResolveLink(docA, lang.Link{Target: "#intro"}); !ok || res.Path != docA || res.Anchor != "intro" {
		t.Errorf("expected same-file anchor to resolve, got %+v %v", res, ok)
	}
	if res, ok := ResolveLink(docA, lang.Link{Target: "docs"}); !ok || res.Path != filepath.Join(docsDir, "README.md") {
		t.Errorf("expected docs/README.md to resolve, got %+v %v", res, ok)
	}

	// Blocked from Markdown: non-md files, extensionless regular files, dir without README.md, URI schemes, go: imports
	blocked := []lang.Link{
		{Target: "script.sh"},
		{Target: "Makefile"},
		{Target: "web"},
		{Target: "missing.md"},
		{Target: "https://example.com", External: true},
		{Target: "http://example.com"},
		{Target: "mailto:user@example.com"},
		{Target: "file:///etc/passwd"},
		{Target: "javascript:alert(1)"},
		{Target: "go:fmt"},
	}
	for _, tc := range blocked {
		if res, ok := ResolveLink(docA, tc); ok {
			t.Errorf("expected strict Markdown policy to block %q, but resolved to %+v", tc.Target, res)
		}
	}
}
