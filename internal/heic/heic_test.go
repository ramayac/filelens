package heic

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func box(typ string, payload []byte) []byte {
	var out bytes.Buffer
	_ = binary.Write(&out, binary.BigEndian, uint32(len(payload)+8))
	out.WriteString(typ)
	out.Write(payload)
	return out.Bytes()
}

func buildSyntheticHEIC() []byte {
	// Minimal TIFF EXIF block (little-endian "II\x2a\x00" with Make="Apple")
	var tiff bytes.Buffer
	tiff.Write([]byte("II\x2a\x00"))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(8)) // IFD0 offset
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(1)) // 1 entry
	// Tag 0x010F (Make), type 2 (ASCII), count 6, offset 26
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x010F))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(2))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(6))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(26))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(0)) // next IFD
	tiff.WriteString("Apple\x00")

	// Exif item payload: 4-byte offset (6) + "Exif\x00\x00" + tiff
	var exifItem bytes.Buffer
	_ = binary.Write(&exifItem, binary.BigEndian, uint32(6))
	exifItem.Write([]byte("Exif\x00\x00"))
	exifItem.Write(tiff.Bytes())

	// ftyp box: major="heic", minor=0, compat="mif1","heic"
	ftypPayload := append([]byte("heic\x00\x00\x00\x00"), []byte("mif1heic")...)
	ftypBox := box("ftyp", ftypPayload)

	// ispe (4032x3024) + irot (1 => 90 deg) inside ipco inside iprp
	var ispePayload [12]byte
	binary.BigEndian.PutUint32(ispePayload[4:8], 4032)
	binary.BigEndian.PutUint32(ispePayload[8:12], 3024)
	ipcoBox := box("ipco", append(box("ispe", ispePayload[:]), box("irot", []byte{1})...))
	iprpBox := box("iprp", ipcoBox)

	// iinf with infe v2 declaring item_ID=2 type="Exif"
	var infePayload [12]byte
	infePayload[0] = 2 // version 2
	binary.BigEndian.PutUint16(infePayload[4:6], 2)
	copy(infePayload[8:12], "Exif")
	var iinfHdr [6]byte
	binary.BigEndian.PutUint16(iinfHdr[4:6], 1)
	iinfBox := box("iinf", append(iinfHdr[:], box("infe", infePayload[:])...))

	// Build iloc with placeholder offset, compute exact meta box length, then patch offset.
	buildMeta := func(exifOffset uint32) []byte {
		var iloc bytes.Buffer
		iloc.Write([]byte{0, 0, 0, 0}) // version=0 flags=0
		iloc.Write([]byte{0x44, 0x00}) // offSize=4, lenSize=4, baseSize=0
		iloc.Write([]byte{0x00, 0x01}) // item_count=1
		iloc.Write([]byte{0x00, 0x02}) // item_ID=2
		iloc.Write([]byte{0x00, 0x00}) // data_ref_idx=0
		iloc.Write([]byte{0x00, 0x01}) // extent_count=1
		_ = binary.Write(&iloc, binary.BigEndian, exifOffset)
		_ = binary.Write(&iloc, binary.BigEndian, uint32(exifItem.Len()))

		var metaPayload bytes.Buffer
		metaPayload.Write([]byte{0, 0, 0, 0}) // FullBox version+flags
		metaPayload.Write(iprpBox)
		metaPayload.Write(iinfBox)
		metaPayload.Write(box("iloc", iloc.Bytes()))
		return box("meta", metaPayload.Bytes())
	}

	probeMeta := buildMeta(0)
	exifAbsOffset := uint32(len(ftypBox) + len(probeMeta) + 8) // +8 for mdat box header
	realMeta := buildMeta(exifAbsOffset)
	mdatBox := box("mdat", exifItem.Bytes())

	var file bytes.Buffer
	file.Write(ftypBox)
	file.Write(realMeta)
	file.Write(mdatBox)
	return file.Bytes()
}

func TestSniffAndParseSyntheticHEIC(t *testing.T) {
	raw := buildSyntheticHEIC()
	if !Sniff(raw) {
		t.Fatal("expected Sniff=true for synthetic HEIC")
	}
	if Sniff([]byte("not heic data at all")) {
		t.Fatal("expected Sniff=false for plain text")
	}

	info, err := Parse(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("Parse synthetic HEIC failed: %v", err)
	}
	if info.Brand != "heic" || info.Width != 4032 || info.Height != 3024 || info.Rotation != 90 {
		t.Fatalf("unexpected HEIC info: %+v", info)
	}
	if !bytes.HasPrefix(info.ExifData, []byte("II\x2a\x00")) {
		t.Fatalf("expected TIFF EXIF header, got %x", info.ExifData)
	}
}

func TestParseRejectsCorruptOrTruncated(t *testing.T) {
	if _, err := Parse(bytes.NewReader([]byte("short")), 5); err == nil {
		t.Fatal("expected error for short input")
	}
	// Valid ftyp but truncated meta box must not panic or hang.
	ftyp := box("ftyp", append([]byte("heic\x00\x00\x00\x00"), []byte("mif1")...))
	trunc := append(ftyp, []byte{0x00, 0x00, 0x00, 0xFF, 'm', 'e', 't', 'a'}...)
	info, err := Parse(bytes.NewReader(trunc), int64(len(trunc)))
	if err != nil || info.Brand != "heic" {
		t.Fatalf("expected graceful partial parse, got info=%+v err=%v", info, err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add(buildSyntheticHEIC())
	f.Add([]byte("not a heic"))
	f.Fuzz(func(t *testing.T, data []byte) {
		_ = Sniff(data)
		_, _ = Parse(bytes.NewReader(data), int64(len(data)))
	})
}
