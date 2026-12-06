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
