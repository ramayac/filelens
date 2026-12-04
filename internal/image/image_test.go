package imageview

import (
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

	seq, err := EncodeKitty(img, 4, 2)
	if err != nil || !strings.HasPrefix(seq, "\x1b_Ga=T,f=100,q=2,") {
		t.Errorf("expected Kitty sequence with q=2 quiet flag, got: %q err=%v", seq, err)
	}
}
