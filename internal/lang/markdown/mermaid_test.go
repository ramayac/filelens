package markdown

import (
	"strings"
	"testing"
)

func TestRenderFlowchartTD(t *testing.T) {
	src := `flowchart TD
    A["CLI Input"] --> B{"Is TTY?"}
    B -->|yes| C["Pager"]
    B -->|no| D["Cat Mode"]
`
	out, ok := RenderMermaid(src)
	if !ok {
		t.Fatal("expected RenderMermaid to succeed for flowchart TD")
	}
	if !strings.Contains(out, "│ CLI Input │") || !strings.Contains(out, "◇ Is TTY? ◇") || !strings.Contains(out, "[yes]") {
		t.Errorf("unexpected flowchart TD output:\n%s", out)
	}
}

func TestRenderFlowchartLR(t *testing.T) {
	src := `graph LR
    A[Read] -->|mmap| B[Render]
`
	out, ok := RenderMermaid(src)
	if !ok {
		t.Fatal("expected RenderMermaid to succeed for graph LR")
	}
	if !strings.Contains(out, "│ Read │") || !strings.Contains(out, "─[mmap]─▶") || !strings.Contains(out, "│ Render │") {
		t.Errorf("unexpected graph LR output:\n%s", out)
	}
}

func TestRenderSequenceDiagram(t *testing.T) {
	src := `sequenceDiagram
    participant U as User
    participant F as FileLens
    U->>F: fl main.go
    F-->>U: highlighted viewport
`
	out, ok := RenderMermaid(src)
	if !ok {
		t.Fatal("expected RenderMermaid to succeed for sequenceDiagram")
	}
	if !strings.Contains(out, "│ User │") || !strings.Contains(out, "│ FileLens │") ||
		!strings.Contains(out, "fl main.go") || !strings.Contains(out, "▶") || !strings.Contains(out, "◀") {
		t.Errorf("unexpected sequence diagram output:\n%s", out)
	}
}

func TestMarkdownTransformMermaidBlocks(t *testing.T) {
	doc := "# Architecture\n\n```mermaid\nflowchart TD\n  A[Start] --> B[End]\n```\n\nDone.\n"
	m := New()
	out, err := m.Transform([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, "# Architecture") || !strings.Contains(s, "│ Start │") || !strings.Contains(s, "Done.") {
		t.Errorf("unexpected transformed markdown:\n%s", s)
	}
}

func TestUnsupportedMermaidFallsBackCleanly(t *testing.T) {
	doc := "```mermaid\npie title Pets\n  \"Dogs\" : 386\n```\n"
	out := string(RenderMermaidBlocks([]byte(doc)))
	if !strings.Contains(out, "pie title Pets") {
		t.Errorf("expected unsupported mermaid block to remain intact:\n%s", out)
	}
}
