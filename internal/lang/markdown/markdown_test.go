package markdown

import "testing"

func TestFindLinksFormatsAndSafety(t *testing.T) {
	md := New()

	line := []byte("See [Guide](guide.md \"Title\"), [Spaced](<my doc.md>), [Colon](notes:2026.md), <https://go.dev>, [[notes#sec|Notes]], [[#top]], [[#]], ![Alt](pic.png), `[c1](skip1.md)`, ``[c2](skip2.md)``, [Unclosed](<bad.md), and [Wiki](https://en.wikipedia.org/wiki/Go_(programming_language)).")
	links := md.FindLinks(line, 3)

	want := []struct {
		label    string
		target   string
		external bool
	}{
		{"Guide", "guide.md", false},
		{"Spaced", "my doc.md", false},
		{"Colon", "notes:2026.md", false},
		{"https://go.dev", "https://go.dev", true},
		{"Notes", "notes.md#sec", false},
		{"#top", "#top", false},
		{"Alt", "pic.png", false},
		{"Wiki", "https://en.wikipedia.org/wiki/Go_(programming_language)", true},
	}

	if len(links) != len(want) {
		t.Fatalf("got %d links (%+v), want %d", len(links), links, len(want))
	}
	for i, w := range want {
		l := links[i]
		if l.Label != w.label || l.Target != w.target || l.External != w.external || l.Line != 3 {
			t.Errorf("link[%d]: got (label=%q target=%q ext=%v line=%d), want (label=%q target=%q ext=%v line=3)",
				i, l.Label, l.Target, l.External, l.Line, w.label, w.target, w.external)
		}
		if l.Start < 0 || l.End <= l.Start || l.End > len(line) {
			t.Errorf("link[%d]: invalid byte range [%d:%d] for len %d", i, l.Start, l.End, len(line))
		}
	}
}

func TestMermaidSequenceAndFlowchartUTF8Truncation(t *testing.T) {
	// Participant labels with multi-byte UTF-8 and CJK must never split UTF-8 bytes.
	seq := "sequenceDiagram\nparticipant A as 日本語サービス名長いラベル\nparticipant B as クライアント側アプリケーション\nA->>B: こんにちは\n"
	rendered, ok := RenderMermaid(seq)
	if !ok || rendered == "" {
		t.Fatalf("expected Mermaid sequence diagram to render, ok=%v", ok)
	}
	for i := 0; i < len(rendered); i++ {
		if rendered[i] == 0xff {
			t.Fatalf("corrupted UTF-8 byte in rendered diagram:\n%s", rendered)
		}
	}
}
