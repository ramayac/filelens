package meta

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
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

func appendPNGChunk(dst *bytes.Buffer, typ string, payload []byte) {
	var ln [4]byte
	binary.BigEndian.PutUint32(ln[:], uint32(len(payload)))
	dst.Write(ln[:])
	dst.WriteString(typ)
	dst.Write(payload)
	crc := crc32.NewIEEE()
	_, _ = crc.Write([]byte(typ))
	_, _ = crc.Write(payload)
	var sum [4]byte
	binary.BigEndian.PutUint32(sum[:], crc.Sum32())
	dst.Write(sum[:])
}

func TestExtractAudioPNGChunksAndColorTable(t *testing.T) {
	reg := all.DefaultRegistry()

	// 1. Minimal FLAC audio metadata (covers fillAudioMeta + color FormatTable)
	var flac bytes.Buffer
	flac.WriteString("fLaC")
	// STREAMINFO (type 0, last=0, len=34): sampleRate=44100 (20 bits), channels=2 (3 bits=1), bps=16 (5 bits=15), samples=44100
	flac.Write([]byte{0x00, 0x00, 0x00, 34})
	si := make([]byte, 34)
	// bytes 10..17 hold sampleRate(20)|ch-1(3)|bps-1(5)|totalSamples(36)
	val := (uint64(44100) << 44) | (uint64(1) << 41) | (uint64(15) << 36) | uint64(44100)
	binary.BigEndian.PutUint64(si[10:18], val)
	flac.Write(si)
	// VORBIS_COMMENT (type 4, last=1)
	var vc bytes.Buffer
	_ = binary.Write(&vc, binary.LittleEndian, uint32(4))
	vc.WriteString("test")
	_ = binary.Write(&vc, binary.LittleEndian, uint32(1))
	tag := "TITLE=Test Track"
	_ = binary.Write(&vc, binary.LittleEndian, uint32(len(tag)))
	vc.WriteString(tag)
	flac.Write([]byte{0x84, 0x00, 0x00, byte(vc.Len())})
	flac.Write(vc.Bytes())

	aInfo, err := Extract("track.flac", flac.Bytes(), reg)
	if err != nil || aInfo.Format != "FLAC" || aInfo.Tags["TITLE"] != "Test Track" {
		t.Fatalf("unexpected FLAC meta: %+v err=%v", aInfo, err)
	}
	var colorTbl bytes.Buffer
	if err := FormatTable(&colorTbl, aInfo, false); err != nil || !strings.Contains(colorTbl.String(), "\x1b[") {
		t.Fatalf("expected colored FormatTable output, err=%v out=%q", err, colorTbl.String())
	}

	// 2. PNG with pHYs, tEXt, zTXt, and iTXt chunks
	var basePNG bytes.Buffer
	if err := png.Encode(&basePNG, image.NewRGBA(image.Rect(0, 0, 6, 4))); err != nil {
		t.Fatal(err)
	}
	raw := basePNG.Bytes()
	var richPNG bytes.Buffer
	richPNG.Write(raw[:len(raw)-12]) // up to IEND

	// pHYs: 2835 px/m (~72 DPI), unit=1 (meter)
	var phys [9]byte
	binary.BigEndian.PutUint32(phys[0:4], 2835)
	binary.BigEndian.PutUint32(phys[4:8], 2835)
	phys[8] = 1
	appendPNGChunk(&richPNG, "pHYs", phys[:])

	// tEXt
	appendPNGChunk(&richPNG, "tEXt", append([]byte("Software\x00"), []byte("FileLens")...))

	// zTXt
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	_, _ = zw.Write([]byte("Compressed Note"))
	_ = zw.Close()
	zPayload := append([]byte("Comment\x00\x00"), zbuf.Bytes()...)
	appendPNGChunk(&richPNG, "zTXt", zPayload)

	// iTXt (uncompressed)
	appendPNGChunk(&richPNG, "iTXt", []byte("Author\x00\x00\x00en\x00\x00Ada"))

	richPNG.Write(raw[len(raw)-12:]) // IEND

	pInfo, err := Extract("rich.png", richPNG.Bytes(), reg)
	if err != nil {
		t.Fatalf("Extract rich PNG: %v", err)
	}
	if pInfo.Properties["dpi"] != "72x72" || pInfo.Tags["Software"] != "FileLens" || pInfo.Tags["Comment"] != "Compressed Note" || pInfo.Tags["Author"] != "Ada" {
		t.Fatalf("unexpected rich PNG metadata: props=%+v tags=%+v", pInfo.Properties, pInfo.Tags)
	}

	// 3. HEIC metadata (pure-Go ftyp + ispe + irot)
	var heicBuf bytes.Buffer
	writeBox := func(dst *bytes.Buffer, typ string, body []byte) {
		_ = binary.Write(dst, binary.BigEndian, uint32(len(body)+8))
		dst.WriteString(typ)
		dst.Write(body)
	}
	writeBox(&heicBuf, "ftyp", append([]byte("heic\x00\x00\x00\x00"), []byte("mif1heic")...))
	var ispe [12]byte
	binary.BigEndian.PutUint32(ispe[4:8], 4032)
	binary.BigEndian.PutUint32(ispe[8:12], 3024)
	var ipco, iprp, metaBody bytes.Buffer
	writeBox(&ipco, "ispe", ispe[:])
	writeBox(&ipco, "irot", []byte{1})
	writeBox(&iprp, "ipco", ipco.Bytes())
	metaBody.Write([]byte{0, 0, 0, 0})
	writeBox(&metaBody, "iprp", iprp.Bytes())
	writeBox(&heicBuf, "meta", metaBody.Bytes())

	hInfo, err := Extract("photo.heic", heicBuf.Bytes(), reg)
	if err != nil || hInfo.Format != "HEIC" || hInfo.Properties["dimensions"] != "4032x3024" || hInfo.Properties["rotation"] != "90°" {
		t.Fatalf("unexpected HEIC meta: %+v err=%v", hInfo, err)
	}
}
