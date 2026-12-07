package term

import "testing"

func TestResolveIconMode(t *testing.T) {
	if got := ResolveIconMode("nerd", true); got != "none" {
		t.Errorf("noColor must force none, got %q", got)
	}
	if got := ResolveIconMode("none", false); got != "none" {
		t.Errorf("explicit none: got %q", got)
	}
	if got := ResolveIconMode("nerd", false); got != "nerd" {
		t.Errorf("explicit nerd: got %q", got)
	}
	if got := ResolveIconMode("unicode", false); got != "unicode" {
		t.Errorf("explicit unicode: got %q", got)
	}

	t.Setenv("KITTY_WINDOW_ID", "")
	t.Setenv("TERM", "xterm-ghostty")
	t.Setenv("TERM_PROGRAM", "")
	if got := ResolveIconMode("auto", false); got != "nerd" {
		t.Errorf("auto on ghostty: got %q, want nerd", got)
	}

	t.Setenv("TERM", "xterm-256color")
	if got := ResolveIconMode("auto", false); got != "unicode" {
		t.Errorf("auto on generic xterm: got %q, want unicode", got)
	}
}

func TestFileIconModes(t *testing.T) {
	if got := FileIcon("main.go", false, false, "none"); got != "" {
		t.Errorf("none mode should return empty string, got %q", got)
	}
	if got := FileIcon("main.go", false, false, "nerd"); got != "\ue627 " {
		t.Errorf("nerd Go icon: got %q", got)
	}
	if got := FileIcon("src", true, false, "nerd"); got != "\ue5ff " {
		t.Errorf("nerd dir icon: got %q", got)
	}
	if got := FileIcon("book.epub", false, false, "unicode"); got != "📕 " {
		t.Errorf("unicode epub icon: got %q", got)
	}
}
