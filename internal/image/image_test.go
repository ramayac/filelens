package imageview

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/nav"
	"github.com/ramayac/filelens/internal/term"
)

func TestSniffFormat(t *testing.T) {
	if f, ok := SniffFormat([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}); !ok || f != "PNG" {
		t.Errorf("PNG sniff failed: %q %v", f, ok)
	}
	if f, ok := SniffFormat([]byte{0xff, 0xd8, 0xff, 0xe0}); !ok || f != "JPEG" {
		t.Errorf("JPEG sniff failed: %q %v", f, ok)
	}
	if f, ok := SniffFormat([]byte("RIFF\x00\x00\x00\x00WEBP")); !ok || f != "WebP" {
		t.Errorf("WebP sniff failed: %q %v", f, ok)
	}
	if _, ok := SniffFormat([]byte("hello world")); ok {
		t.Error("plain text should not sniff as image")
	}
}

func TestRenderHalfBlockAndKitty(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 128, A: 255})
		}
	}
	lines := RenderHalfBlock(img, 4, 2)
	if len(lines) != 2 || !strings.Contains(lines[0], "▀") || !strings.Contains(lines[0], "38;2;255;0;128") {
		t.Errorf("unexpected half-block output: %v", lines)
	}

	seq, err := EncodeKittyMode(img, 4, 2, ModeFit)
	if err != nil || !strings.HasPrefix(seq, "\x1b_Ga=T,f=100,q=2,") {
		t.Errorf("expected Kitty sequence with q=2 quiet flag, got: %q err=%v", seq, err)
	}
}

func TestEncodeKittyAspectRatioModes(t *testing.T) {
	// Portrait Letter-ratio image (85x110) in a wide 100x30 terminal
	portrait := image.NewRGBA(image.Rect(0, 0, 85, 110))

	fitSeq, err := EncodeKittyMode(portrait, 100, 30, ModeFit)
	if err != nil {
		t.Fatal(err)
	}
	// Portrait in a wide terminal is height-bound: must pass r=30 and NOT stretch c=100
	if !strings.Contains(fitSeq, ",r=30,") || strings.Contains(fitSeq, ",c=100,") {
		t.Errorf("ModeFit should constrain height only for portrait, got: %q", fitSeq)
	}

	wideSeq, err := EncodeKittyMode(portrait, 100, 30, ModeWide)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(wideSeq, ",c=100,") || strings.Contains(wideSeq, ",r=") {
		t.Errorf("ModeWide should constrain width only, got: %q", wideSeq)
	}

	origSeq, err := EncodeKittyMode(portrait, 100, 30, ModeOrig)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(origSeq, ",c=") || strings.Contains(origSeq, ",r=") {
		t.Errorf("ModeOrig should omit c= and r=, got: %q", origSeq)
	}
}

func TestDecodeSafeRejectsPixelBomb(t *testing.T) {
	// Build a minimal PNG signature + IHDR claiming 20000x20000 pixels (400 MP > 100 MP cap).
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], 20000)
	binary.BigEndian.PutUint32(ihdr[4:8], 20000)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // RGBA
	var chunkLen [4]byte
	binary.BigEndian.PutUint32(chunkLen[:], uint32(len(ihdr)))
	buf.Write(chunkLen[:])
	chunk := append([]byte("IHDR"), ihdr...)
	buf.Write(chunk)
	var crc [4]byte
	binary.BigEndian.PutUint32(crc[:], crc32.ChecksumIEEE(chunk))
	buf.Write(crc[:])

	if _, _, err := DecodeSafe(buf.Bytes()); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("expected pixel-bomb rejection error, got: %v", err)
	}
}

func TestDetectProtocolAndScaleModeString(t *testing.T) {
	t.Setenv("KITTY_WINDOW_ID", "1")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TERM_PROGRAM", "")
	if DetectProtocol() != ProtocolKitty {
		t.Error("expected ProtocolKitty when KITTY_WINDOW_ID is set")
	}
	t.Setenv("KITTY_WINDOW_ID", "")
	t.Setenv("TERM", "xterm-ghostty")
	if DetectProtocol() != ProtocolKitty {
		t.Error("expected ProtocolKitty for xterm-ghostty")
	}
	t.Setenv("TERM", "xterm-256color")
	if DetectProtocol() != ProtocolHalfBlock {
		t.Error("expected ProtocolHalfBlock for generic xterm")
	}
	if ModeFit.String() != "fit" || ModeWide.String() != "wide" || ModeOrig.String() != "orig" {
		t.Errorf("unexpected scale mode strings: %q %q %q", ModeFit, ModeWide, ModeOrig)
	}
}

func TestRunViewerToggleOverlayAndExtraKeyPrecedence(t *testing.T) {
	outFile, err := os.Create(filepath.Join(t.TempDir(), "tty.out"))
	if err != nil {
		t.Fatal(err)
	}
	defer outFile.Close()

	base := image.NewRGBA(image.Rect(0, 0, 8, 8))
	annotated := image.NewRGBA(image.Rect(0, 0, 8, 8))
	annotated.SetRGBA(0, 0, color.RGBA{R: 52, G: 211, B: 153, A: 255})

	overlayCalls := 0
	onKeyCalledForB := false
	var seenBadges []string

	tty := term.NewTestTTY(outFile,
		term.KeyEvent{Kind: term.KeyRune, Rune: 'b'}, // toggle ON
		term.KeyEvent{Kind: term.KeyRune, Rune: 'b'}, // toggle OFF
		term.KeyEvent{Kind: term.KeyRune, Rune: 'b'}, // toggle ON (must hit cache)
		term.KeyEvent{Kind: term.KeyRune, Rune: 'q'}, // quit
	)
	cfg := config.Default()
	cfg.NoColor = true

	_, err = RunViewer(tty, cfg, ViewerSpec{
		Path:      "test.png",
		HelpTitle: "Test",
		ExtraKeys: []ExtraKey{{
			Key:  'b',
			Hint: "b:box",
			ToggleOverlay: func(_ image.Image) (image.Image, string, string, error) {
				overlayCalls++
				return annotated, "ocr:1", "OCR boxes: 1 span(s)", nil
			},
		}},
		BaseImage: func() (image.Image, string) {
			return base, ""
		},
		RenderBody: func(dst *bytes.Buffer, dispImg image.Image, dispB64, badge, _ string, proto Protocol, w, h, bodyH int, scale ScaleMode) string {
			seenBadges = append(seenBadges, badge)
			WriteFrame(dst, dispImg, dispB64, proto, w, h, bodyH, scale, 1.0, true)
			return " test.png"
		},
		OnKey: func(ev term.KeyEvent, _ *ScaleMode) (nav.BrowseAction, bool) {
			if ev.Kind == term.KeyRune && ev.Rune == 'b' {
				onKeyCalledForB = true
			}
			return nav.BrowseQuit, false
		},
	})
	if err != nil {
		t.Fatalf("RunViewer failed: %v", err)
	}
	if onKeyCalledForB {
		t.Fatal("ExtraKey 'b' should not fall through to ViewerSpec.OnKey")
	}
	if overlayCalls != 1 {
		t.Fatalf("expected ToggleOverlay cached to 1 call for unchanged base image, got %d", overlayCalls)
	}
	// Frames: initial ("") -> b ON (" [ocr:1]") -> b OFF ("") -> b ON (" [ocr:1]")
	if len(seenBadges) < 4 || seenBadges[0] != "" || seenBadges[1] != " [ocr:1]" || seenBadges[2] != "" || seenBadges[3] != " [ocr:1]" {
		t.Fatalf("unexpected overlay badge sequence: %#v", seenBadges)
	}
}

func TestRunLazyMetaLoading(t *testing.T) {
	var pb bytes.Buffer
	if err := png.Encode(&pb, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfg := config.Default()
	cfg.NoColor = true

	// 1. Opening and quitting without 'm'/'i' must never invoke loadMeta.
	calls := 0
	f1, err := os.Create(filepath.Join(dir, "tty1.out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f1.Close()
	tty1 := term.NewTestTTY(f1, term.KeyEvent{Kind: term.KeyRune, Rune: 'q'})
	if _, err := Run(tty1, "photo.png", pb.Bytes(), func() []string {
		calls++
		return []string{"Format: PNG"}
	}, cfg, false, nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if calls != 0 {
		t.Fatalf("expected 0 loadMeta calls on image open without 'm', got %d", calls)
	}

	// 2. Pressing 'm' twice loads metadata once and caches it.
	f2, err := os.Create(filepath.Join(dir, "tty2.out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	tty2 := term.NewTestTTY(f2,
		term.KeyEvent{Kind: term.KeyRune, Rune: 'm'},
		term.KeyEvent{Kind: term.KeyRune, Rune: 'm'},
		term.KeyEvent{Kind: term.KeyRune, Rune: 'i'},
		term.KeyEvent{Kind: term.KeyRune, Rune: 'q'},
	)
	if _, err := Run(tty2, "photo.png", pb.Bytes(), func() []string {
		calls++
		return []string{"Format: PNG"}
	}, cfg, false, nil); err != nil {
		t.Fatalf("Run with 'm' failed: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected loadMeta cached at 1 call across m/i toggles, got %d", calls)
	}
}

func TestWriteFrameKittyAndViewerKeys(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	var pb bytes.Buffer
	if err := png.Encode(&pb, img); err != nil {
		t.Fatal(err)
	}
	b64, err := KittyBase64(img, pb.Bytes())
	if err != nil || b64 == "" {
		t.Fatalf("KittyBase64 failed: %v", err)
	}

	// WriteFrame Kitty cached and uncached paths
	var dstCached, dstUncached bytes.Buffer
	WriteFrame(&dstCached, img, b64, ProtocolKitty, 80, 24, 23, ModeFit, 1.0, false)
	WriteFrame(&dstUncached, img, "", ProtocolKitty, 80, 24, 23, ModeWide, 1.0, false)
	if !strings.Contains(dstCached.String(), "\x1b_Ga=T,f=100,q=2,") || !strings.Contains(dstUncached.String(), "\x1b_Ga=T,f=100,q=2,") {
		t.Fatalf("expected Kitty escape sequences in WriteFrame output")
	}

	// DecodeSafe negative cases
	if _, _, err := DecodeSafe([]byte("not an image")); err == nil {
		t.Error("expected DecodeSafe error on corrupt data")
	}

	// Drive Run with ?, Esc, z, -, +, y, q keys
	fOut, err := os.Create(filepath.Join(t.TempDir(), "tty.out"))
	if err != nil {
		t.Fatal(err)
	}
	defer fOut.Close()
	tty := term.NewTestTTY(fOut,
		term.KeyEvent{Kind: term.KeyRune, Rune: '?'},
		term.KeyEvent{Kind: term.KeyEsc},
		term.KeyEvent{Kind: term.KeyRune, Rune: 'z'},
		term.KeyEvent{Kind: term.KeyRune, Rune: '-'},
		term.KeyEvent{Kind: term.KeyRune, Rune: '+'},
		term.KeyEvent{Kind: term.KeyRune, Rune: 'y'},
		term.KeyEvent{Kind: term.KeyRune, Rune: 'q'},
	)
	cfg := config.Default()
	cfg.NoColor = true
	if _, err := Run(tty, "photo.png", pb.Bytes(), nil, cfg, true, nil); err != nil {
		t.Fatalf("Run interactive keys failed: %v", err)
	}
}
