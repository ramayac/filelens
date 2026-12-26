package meta

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ramayac/filelens/internal/archive"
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
	lines := FormatLines(info)
	if len(lines) == 0 || !strings.Contains(strings.Join(lines, "\n"), "Go") {
		t.Errorf("unexpected FormatLines: %v", lines)
	}
}

func TestExtractZipPDFTorrentBinaryAndDisk(t *testing.T) {
	reg := all.DefaultRegistry()

	// 1. ZIP from disk (exercises os.Stat + bounded file read + ZIP metadata)
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "pack.zip")
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	_ = zw.SetComment("zip-note")
	w, _ := zw.Create("a.txt")
	_, _ = w.Write([]byte("hello world hello world"))
	_ = zw.Close()
	if err := os.WriteFile(zipPath, zb.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	zInfo, err := Extract(zipPath, nil, reg)
	if err != nil {
		t.Fatalf("Extract zip from disk: %v", err)
	}
	if zInfo.Format != "ZIP" || zInfo.Properties["entries"] != "1" || zInfo.Tags["comment"] != "zip-note" {
		t.Errorf("unexpected ZIP info: %+v", zInfo)
	}

	// 2. PDF metadata
	pdfRaw := []byte("%PDF-1.7\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")
	pInfo, err := Extract("doc.pdf", pdfRaw, reg)
	if err != nil {
		t.Fatalf("Extract PDF: %v", err)
	}
	if pInfo.Format != "PDF" || pInfo.Properties["pdf_version"] != "1.7" {
		t.Errorf("unexpected PDF info: %+v", pInfo)
	}

	// 3. BitTorrent metadata
	torRaw := []byte("d8:announce19:http://tracker/test7:comment4:note10:created by2:fl4:infod6:lengthi1024e4:name8:demo.iso12:piece lengthi512e6:pieces40:01234567890123456789012345678901234567897:privatei1eee")
	tInfo, err := Extract("demo.torrent", torRaw, reg)
	if err != nil {
		t.Fatalf("Extract torrent: %v", err)
	}
	if tInfo.Format != "Torrent" || tInfo.Properties["private"] != "true" || tInfo.Tags["name"] != "demo.iso" {
		t.Errorf("unexpected Torrent info: %+v", tInfo)
	}

	// 4. Binary fallback
	bInfo, err := Extract("blob.bin", []byte{0x00, 0x01, 0x02, 0x03, 0xff}, reg)
	if err != nil || bInfo.Format != "Binary" {
		t.Fatalf("expected Binary format, got %+v err=%v", bInfo, err)
	}

	// 5. /dev/null special device
	if nInfo, err := Extract("/dev/null", nil, reg); err != nil || nInfo.Format != "Plain Text" {
		t.Errorf("expected /dev/null Plain Text, got %+v err=%v", nInfo, err)
	}

	// 6. FormatJSON with multiple items emits JSON array
	var arr bytes.Buffer
	if err := FormatJSON(&arr, []*Info{zInfo, pInfo}); err != nil {
		t.Fatal(err)
	}
	var decoded []Info
	if err := json.Unmarshal(arr.Bytes(), &decoded); err != nil || len(decoded) != 2 {
		t.Fatalf("expected 2-element JSON array, got err=%v len=%d", err, len(decoded))
	}

	// 7. pngColorType and isoMetaInfo helpers
	for _, ct := range []byte{0, 2, 3, 4, 6, 99} {
		if pngColorType(ct) == "" {
			t.Errorf("empty pngColorType(%d)", ct)
		}
	}
	isoInfo := isoMetaInfo("disc.iso", 4096, "2026-01-01T00:00:00Z", &archive.Listing{
		VolumeID:     "VOL1",
		BlockSize:    2048,
		Entries:      []archive.Entry{{Name: "a.txt", UncompressedSize: 10}},
		TotalRaw:     10,
		TotalEntries: 1,
	})
	if isoInfo.Format != "ISO 9660" || isoInfo.Tags["volume_id"] != "VOL1" {
		t.Errorf("unexpected isoMetaInfo: %+v", isoInfo)
	}

	// 8. EPUB metadata
	var eb bytes.Buffer
	ezw := zip.NewWriter(&eb)
	mh := &zip.FileHeader{Name: "mimetype", Method: zip.Store}
	mw, _ := ezw.CreateHeader(mh)
	_, _ = mw.Write([]byte("application/epub+zip"))
	cw, _ := ezw.Create("META-INF/container.xml")
	_, _ = cw.Write([]byte(`<container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`))
	ow, _ := ezw.Create("content.opf")
	_, _ = ow.Write([]byte(`<package><metadata><dc:title>Book</dc:title><dc:creator>Author</dc:creator></metadata><manifest><item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c1"/></spine></package>`))
	ch, _ := ezw.Create("c1.xhtml")
	_, _ = ch.Write([]byte(`<html><body><h1>Ch 1</h1><p>Hello EPUB.</p></body></html>`))
	_ = ezw.Close()
	eInfo, err := Extract("book.epub", eb.Bytes(), reg)
	if err != nil || eInfo.Format != "EPUB" || eInfo.Properties["chapters"] != "1" || eInfo.Tags["Title"] != "Book" {
		t.Fatalf("unexpected EPUB meta: %+v err=%v", eInfo, err)
	}

	// 9. Disk EPUB + Directory metadata (-m <dir>)
	epubDisk := filepath.Join(dir, "book.epub")
	if err := os.WriteFile(epubDisk, eb.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	eDiskInfo, err := Extract(epubDisk, nil, reg)
	if err != nil || eDiskInfo.Format != "EPUB" || eDiskInfo.Properties["chapters"] != "1" {
		t.Fatalf("unexpected disk EPUB meta: %+v err=%v", eDiskInfo, err)
	}
	subDir := filepath.Join(dir, "nested")
	_ = os.Mkdir(subDir, 0o755)
	dInfo, err := Extract(dir, nil, reg)
	if err != nil || dInfo.Format != "Directory" || dInfo.Properties["dirs"] != "1" || dInfo.Properties["files"] != "2" {
		t.Fatalf("unexpected Directory meta: %+v err=%v", dInfo, err)
	}
}
