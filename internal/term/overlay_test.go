package term

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rivo/uniseg"
)

func TestCopyOSC52(t *testing.T) {
	var buf bytes.Buffer
	if err := CopyOSC52(&buf, "/tmp/demo.txt"); err != nil {
		t.Fatal(err)
	}
	want := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte("/tmp/demo.txt")) + "\x07"
	if buf.String() != want {
		t.Errorf("CopyOSC52 got %q, want %q", buf.String(), want)
	}
}

func TestShortPath(t *testing.T) {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		sub := filepath.Join(home, "Downloads", "photos")
		if got := ShortPath(sub, 80); got != "~/Downloads/photos" {
			t.Errorf("ShortPath home: got %q, want ~/Downloads/photos", got)
		}
	}
	trunc := ShortPath("/very/long/directory/path/photos", 14)
	if !strings.HasPrefix(trunc, "…") || !strings.HasSuffix(trunc, "photos") || uniseg.StringWidth(trunc) > 14 {
		t.Errorf("ShortPath truncate: got %q (width=%d)", trunc, uniseg.StringWidth(trunc))
	}
}

func TestColorPermAndHighlightSubstring(t *testing.T) {
	if got := ColorPerm("drwxr-xr-x", true); got != "drwxr-xr-x" {
		t.Errorf("ColorPerm noColor: got %q", got)
	}
	colored := ColorPerm("drwxr-xr-x", false)
	if !strings.Contains(colored, "\x1b[") || !strings.HasSuffix(colored, Reset) {
		t.Errorf("ColorPerm colored: got %q", colored)
	}

	hl := HighlightSubstring("hello_world.txt", "WORLD", false)
	if !strings.Contains(hl, "\x1b[1;4;38;5;221mworld\x1b[0m") {
		t.Errorf("HighlightSubstring got %q", hl)
	}
	if got := HighlightSubstring("hello.txt", "hello", true); got != "hello.txt" {
		t.Errorf("HighlightSubstring noColor got %q", got)
	}
}

func TestRenderOverlay(t *testing.T) {
	var dst bytes.Buffer
	RenderOverlay(&dst, 80, 24, "Help", []string{"j/k  Scroll", "q    Quit"}, "Press ? to close", true)
	out := dst.String()
	for _, want := range []string{"╭─ Help", "j/k  Scroll", "Press ? to close", "╰"} {
		if !strings.Contains(out, want) {
			t.Errorf("RenderOverlay missing %q in:\n%s", want, out)
		}
	}
}
