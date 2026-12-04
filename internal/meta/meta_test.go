package meta

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/ramayac/filelens/internal/lang/all"
)

func buildPNGWithText(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 16, 8))
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	// Insert a tEXt chunk before the final 12-byte IEND chunk
	textData := []byte("Software\x00filelens-test")
	var chunk bytes.Buffer
	_ = binary.Write(&chunk, binary.BigEndian, uint32(len(textData)))
	chunk.WriteString("tEXt")
	chunk.Write(textData)
	chunk.Write([]byte{0, 0, 0, 0}) // dummy CRC (not validated by reader)

	out := make([]byte, 0, len(raw)+chunk.Len())
	out = append(out, raw[:len(raw)-12]...)
	out = append(out, chunk.Bytes()...)
	out = append(out, raw[len(raw)-12:]...)
	return out
}

func TestExtractPNGMetadataAndJSON(t *testing.T) {
	info, err := Extract("sample.png", buildPNGWithText(t), all.DefaultRegistry())
	if err != nil {
		t.Fatalf("Extract PNG: %v", err)
	}
	if info.Format != "PNG" || info.Properties["dimensions"] != "16x8" {
		t.Errorf("unexpected PNG props: %+v", info)
	}
	if info.Tags["Software"] != "filelens-test" {
		t.Errorf("expected PNG tEXt Software tag, got %+v", info.Tags)
	}

	var js bytes.Buffer
	if err := FormatJSON(&js, []*Info{info}); err != nil {
		t.Fatal(err)
	}
	var decoded Info
	if err := json.Unmarshal(js.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}
	if decoded.Tags["Software"] != "filelens-test" {
		t.Errorf("round-trip JSON mismatch: %+v", decoded)
	}
}

func TestExtractJPEGExif(t *testing.T) {
	// Minimal JPEG SOI + APP1 Exif (Little-Endian TIFF with Make="Nikon") + EOI
	var tiff bytes.Buffer
	tiff.WriteString("II")
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(42))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(8))
	// IFD0: 1 entry (Make 0x010f, ASCII, count 6, offset 26)
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(1))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x010f))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(2))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(6))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(26))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(0)) // next IFD
	tiff.WriteString("Nikon\x00")

	var jpg bytes.Buffer
	jpg.Write([]byte{0xff, 0xd8}) // SOI
	seg := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	jpg.Write([]byte{0xff, 0xe1})
	_ = binary.Write(&jpg, binary.BigEndian, uint16(len(seg)+2))
	jpg.Write(seg)
	jpg.Write([]byte{0xff, 0xd9}) // EOI

	info, err := Extract("photo.jpg", jpg.Bytes(), all.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if info.Format != "JPEG" || info.Tags["Make"] != "Nikon" {
		t.Errorf("expected JPEG EXIF Make=Nikon, got %+v", info)
	}
}

func TestExtractTextMetadata(t *testing.T) {
	info, err := Extract("main.go", []byte("package main\nfunc main() {}\n"), all.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if info.Format != "Go" || info.Properties["lines"] != "2" || info.Properties["line_endings"] != "LF" {
		t.Errorf("unexpected Go meta: %+v", info)
	}
	var tbl bytes.Buffer
	_ = FormatTable(&tbl, info, true)
	if !strings.Contains(tbl.String(), "Format:") || !strings.Contains(tbl.String(), "Go") {
		t.Errorf("unexpected table output:\n%s", tbl.String())
	}
}
