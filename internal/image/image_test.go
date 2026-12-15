package imageview

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"strings"
	"testing"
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
