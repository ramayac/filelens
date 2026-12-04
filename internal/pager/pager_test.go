package pager

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/lang/golang"
	"github.com/ramayac/filelens/internal/lang/markdown"
	"github.com/ramayac/filelens/internal/term"
)

func TestRenderRangePaneMode(t *testing.T) {
	buf := buffer.FromBytes("test.go", []byte("package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n"))
	cfg := config.Default()
	cfg.NoColor = true
	var out bytes.Buffer
	if err := RenderRange(&out, buf, golang.New(), cfg, 3, 4); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "3 │ func main() {") || !strings.Contains(got, "4 │     println(\"hi\")") {
		t.Errorf("unexpected pane output:\n%s", got)
	}
	if strings.Contains(got, "package main") {
		t.Error("line 1 should not be in range 3-4")
	}
}

func TestDeterministicViewportSnapshot(t *testing.T) {
	src := "# Title 🚀\n\nSee [Guide](guide.md) for details.\n"
	buf := buffer.FromBytes("doc.md", []byte(src))
	cfg := config.Default()
	p := New(buf, markdown.New(), cfg, Options{})

	var frame bytes.Buffer
	if err := p.RenderFrame(&frame, 80, 10); err != nil {
		t.Fatal(err)
	}
	s := frame.String()
	if !strings.Contains(s, "Title 🚀") {
		t.Errorf("expected emoji title in frame: %q", s)
	}
	if !strings.Contains(s, "doc.md") || !strings.Contains(s, "Markdown") {
		t.Errorf("expected status bar metadata in frame: %q", s)
	}
	if len(p.visibleLinks) != 1 || p.visibleLinks[0].Target != "guide.md" {
		t.Errorf("expected 1 visible link, got %+v", p.visibleLinks)
	}

	// Tab focuses the link, Enter follows it
	p.handleKey(term.KeyEvent{Kind: term.KeyTab}, 9)
	res, done := p.handleKey(term.KeyEvent{Kind: term.KeyEnter}, 9)
	if !done || res.Action != ActionFollowLink || res.Link.Target != "guide.md" {
		t.Errorf("expected ActionFollowLink(guide.md), got %+v done=%v", res, done)
	}
}

func TestSearchAndFilter(t *testing.T) {
	buf := buffer.FromBytes("log.txt", []byte("INFO start\nERROR boom\nINFO ok\nERROR again\n"))
	p := New(buf, golang.New(), config.Default(), Options{})
	p.searchQuery = "error" // smartcase -> case-insensitive
	if !p.jumpMatch(1) || p.topLine != 1 {
		t.Errorf("expected jump to line 1, got %d", p.topLine)
	}
	if !p.jumpMatch(1) || p.topLine != 3 {
		t.Errorf("expected jump to line 3, got %d", p.topLine)
	}

	p.filterQuery = "ERROR"
	p.rebuildFilter()
	if p.viewLineCount() != 2 {
		t.Errorf("expected 2 filtered lines, got %d", p.viewLineCount())
	}
}
