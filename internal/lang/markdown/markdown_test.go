package markdown

import "testing"

func TestFindLinksFormatsAndSafety(t *testing.T) {
	md := New()

	line := []byte("See [Guide](guide.md \"Title\"), [Spaced](<my doc.md>), <https://go.dev>, [[notes#sec|Notes]], [[#top]], `[code](skip.md)`, and [JS](javascript:alert(1)).")
	links := md.FindLinks(line, 3)

	want := []struct {
		target   string
		external bool
	}{
		{"guide.md", false},
		{"my doc.md", false},
		{"https://go.dev", true},
		{"notes.md#sec", false},
		{"#top", false},
		{"javascript:alert(1)", true},
	}

	if len(links) != len(want) {
		t.Fatalf("got %d links (%+v), want %d", len(links), links, len(want))
	}
	for i, w := range want {
		if links[i].Target != w.target || links[i].External != w.external {
			t.Errorf("link[%d]: got (%q, ext=%v), want (%q, ext=%v)", i, links[i].Target, links[i].External, w.target, w.external)
		}
		if links[i].Line != 3 {
			t.Errorf("link[%d]: got line %d, want 3", i, links[i].Line)
		}
	}
}
