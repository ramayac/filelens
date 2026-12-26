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

func TestWordWrapRanges(t *testing.T) {
	// 1. Breaks cleanly at word boundaries
	chunks := WordWrapRanges("The quick brown fox jumps over the lazy dog", 16)
	want := []string{"The quick brown", "fox jumps over", "the lazy dog"}
	if len(chunks) != len(want) {
		t.Fatalf("got %d chunks (%+v), want %d", len(chunks), chunks, len(want))
	}
	for i, w := range want {
		if chunks[i].Text != w {
			t.Errorf("chunk %d: got %q, want %q", i, chunks[i].Text, w)
		}
	}

	// 2. Exact-width word boundary skips the overflowing space cleanly
	exact := WordWrapRanges("hello world", 5)
	if len(exact) != 2 || exact[0].Text != "hello" || exact[1].Text != "world" {
		t.Errorf("exact boundary: got %+v", exact)
	}

	// 3. Single token wider than maxCols falls back to character wrap
	long := WordWrapRanges("abcdefghij", 4)
	if len(long) != 3 || long[0].Text != "abcd" || long[1].Text != "efgh" || long[2].Text != "ij" {
		t.Errorf("long word fallback: got %+v", long)
	}

	// 4. Preserves leading indentation without emitting a blank first row
	indent := WordWrapRanges("    alpha beta gamma", 12)
	if len(indent) < 2 || indent[0].Text != "    alpha" {
		t.Errorf("indented wrap: got %+v", indent)
	}

	// 5. Empty line produces one empty chunk
	empty := WordWrapRanges("", 20)
	if len(empty) != 1 || empty[0].Text != "" {
		t.Errorf("empty wrap: got %+v", empty)
	}
}

func TestTruncateColsAndSliceBytesASCIIFastPath(t *testing.T) {
	// Grapheme-safe truncation with wide CJK and emoji characters
	got, w := TruncateCols("日本語テスト", 7)
	if got != "日本語…" || w != 7 {
		t.Errorf("TruncateCols CJK: got (%q, %d), want (\"日本語…\", 7)", got, w)
	}
	if s, w := TruncateCols("short", 10); s != "short" || w != 5 {
		t.Errorf("TruncateCols short: got (%q, %d)", s, w)
	}
	if s, w := TruncateCols("wide", 1); s != "…" || w != 1 {
		t.Errorf("TruncateCols(1): got (%q, %d)", s, w)
	}
	if s, w := TruncateCols("wide", 0); s != "" || w != 0 {
		t.Errorf("TruncateCols(0): got (%q, %d)", s, w)
	}

	// SliceBytesColsRange ASCII fast-path and out-of-range startCol
	line := []byte("0123456789abcdef")
	vis, used, sb, eb := SliceBytesColsRange(line, 4, 6)
	if string(vis) != "456789" || used != 6 || sb != 4 || eb != 10 {
		t.Errorf("SliceBytesColsRange(4,6): got (%q, %d, %d, %d)", vis, used, sb, eb)
	}
	vis2, used2, sb2, eb2 := SliceBytesColsRange(line, 50, 6)
	if len(vis2) != 0 || used2 != 0 || sb2 != len(line) || eb2 != len(line) {
		t.Errorf("SliceBytesColsRange past end: got (%q, %d, %d, %d)", vis2, used2, sb2, eb2)
	}

	// ClassifyFile shared extension categories (including .heic)
	if ClassifyFile("photo.HEIC") != CatImage || ClassifyFile("archive.iso") != CatArchive || ClassifyFile("song.flac") != CatAudio {
		t.Error("unexpected ClassifyFile category results")
	}
}

func BenchmarkSliceBytesColsRangeASCII(b *testing.B) {
	line := bytes.Repeat([]byte("abcdefghij"), 10_000) // 100 KB minified ASCII line
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		_, used, _, _ := SliceBytesColsRange(line, 0, 120)
		if used != 120 {
			b.Fatal(used)
		}
	}
}
