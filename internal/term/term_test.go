package term

import (
	"bytes"
	"testing"
)

func TestDisplayWidthAndEmojiGraphemes(t *testing.T) {
	if w := DisplayWidth("hello"); w != 5 {
		t.Errorf("ascii width: got %d, want 5", w)
	}
	// ZWJ family emoji is a single 2-cell grapheme cluster
	if w := DisplayWidth("👨‍👩‍👧‍👦"); w != 2 {
		t.Errorf("ZWJ emoji width: got %d, want 2", w)
	}
	// Flag emoji is 2 cells
	if w := DisplayWidth("🇺🇸"); w != 2 {
		t.Errorf("flag emoji width: got %d, want 2", w)
	}
	// CJK wide chars
	if w := DisplayWidth("日本"); w != 4 {
		t.Errorf("CJK width: got %d, want 4", w)
	}
}

func TestSliceColsPreservesGraphemes(t *testing.T) {
	s := "a🚀b👨‍👩‍👧‍👦c"
	got, used := SliceCols(s, 0, 4)
	if got != "a🚀b" || used != 4 {
		t.Errorf("SliceCols(0,4): got (%q, %d), want (\"a🚀b\", 4)", got, used)
	}
	// Starting mid-emoji (col 2 is second half of 🚀) pads with space
	got2, _ := SliceCols(s, 2, 4)
	if got2 != " b👨‍👩‍👧‍👦" {
		t.Errorf("SliceCols(2,4): got %q, want %q", got2, " b👨‍👩‍👧‍👦")
	}
}

func TestSanitizeESC(t *testing.T) {
	raw := []byte("\x1b[31mred\x1b[0m\x1b]0;pwn\x07")
	safe := string(SanitizeESC(raw, false))
	if safe != "^[[31mred^[[0m^[]0;pwn^G" {
		t.Errorf("strict sanitize got %q", safe)
	}
	allowSGR := string(SanitizeESC(raw, true))
	if allowSGR != "\x1b[31mred\x1b[0m^[]0;pwn^G" {
		t.Errorf("allowSGR sanitize got %q", allowSGR)
	}
}

func TestParseKey(t *testing.T) {
	cases := []struct {
		in   []byte
		want KeyKind
	}{
		{[]byte("q"), KeyRune},
		{[]byte("\x1b[A"), KeyUp},
		{[]byte("\x1b[B"), KeyDown},
		{[]byte("\x1b[5~"), KeyPgUp},
		{[]byte("\x1b[6~"), KeyPgDn},
		{[]byte("\x1b[Z"), KeyShiftTab},
		{[]byte("\x1b[<0;12;5M"), KeyMouseClick},
		{[]byte("\x1b[<64;1;1M"), KeyMouseWheelUp},
		{[]byte{15}, KeyCtrlO},
	}
	for _, tc := range cases {
		ev, n := ParseKey(tc.in)
		if ev.Kind != tc.want || n != len(tc.in) {
			t.Errorf("ParseKey(%q) = (%v, %d), want (%v, %d)", tc.in, ev.Kind, n, tc.want, len(tc.in))
		}
	}
	ev, _ := ParseKey([]byte("\x1b[<0;12;5M"))
	if ev.MouseX != 11 || ev.MouseY != 4 {
		t.Errorf("expected 0-based (11,4), got (%d,%d)", ev.MouseX, ev.MouseY)
	}
}

func TestTrimLastRuneAndANSISlice(t *testing.T) {
	if got := TrimLastRune("café🚀"); got != "café" {
		t.Errorf("TrimLastRune emoji: got %q, want %q", got, "café")
	}
	if got := TrimLastRune("café"); got != "caf" {
		t.Errorf("TrimLastRune accent: got %q, want %q", got, "caf")
	}

	// ANSI SGR codes must not consume display columns in SliceCols
	colored := "\x1b[31mhello\x1b[0m world"
	vis, used := SliceCols(colored, 0, 5)
	if vis != "\x1b[31mhello" || used != 5 {
		t.Errorf("ANSI SliceCols(0,5) = (%q, %d), want (\"\\x1b[31mhello\", 5)", vis, used)
	}
}

func TestParseKeyIgnoresKittyAPCResponse(t *testing.T) {
	// Ghostty / Kitty may reply with APC sequences like \x1b_Gi=1;OK\x1b\\ on stdin.
	// ParseKey must swallow the entire APC sequence as KeyNone instead of emitting KeyEsc + runes.
	in := []byte("\x1b_Gi=1;OK\x1b\\q")
	ev, n := ParseKey(in)
	if ev.Kind != KeyNone || n != len("\x1b_Gi=1;OK\x1b\\") {
		t.Fatalf("ParseKey(APC) = (%v, %d), want (KeyNone, %d)", ev.Kind, n, len("\x1b_Gi=1;OK\x1b\\"))
	}
	ev2, _ := ParseKey(in[n:])
	if ev2.Kind != KeyRune || ev2.Rune != 'q' {
		t.Fatalf("after APC, expected 'q', got %+v", ev2)
	}
}

func TestScreenFrame(t *testing.T) {
	var out bytes.Buffer
	s := NewScreen(&out)
	s.BeginFrame()
	s.Buf().WriteString("hello")
	if err := s.EndFrame(); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out.Bytes(), []byte(SyncStart+CursorHome)) || !bytes.HasSuffix(out.Bytes(), []byte(SyncEnd)) {
		t.Errorf("unexpected frame framing: %q", out.String())
	}
}
