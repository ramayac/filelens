package audio

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func buildSyntheticFLAC() []byte {
	var buf bytes.Buffer
	buf.WriteString("fLaC")

	// Block 0: STREAMINFO (34 bytes, not last)
	buf.Write([]byte{0x00, 0x00, 0x00, 34})
	si := make([]byte, 34)
	// Pack sampleRate=44100 (0x0AC44), channels=2 (1), bps=16 (15), totalSamples=44100*3 (132300)
	sr := uint32(44100)
	ch := uint32(2 - 1)
	bps := uint32(16 - 1)
	total := uint64(44100 * 3)
	si[10] = byte(sr >> 12)
	si[11] = byte(sr >> 4)
	si[12] = byte((sr&0x0f)<<4) | byte(ch<<1) | byte((bps>>4)&0x01)
	si[13] = byte((bps&0x0f)<<4) | byte((total>>32)&0x0f)
	binary.BigEndian.PutUint32(si[14:18], uint32(total))
	buf.Write(si)

	// Block 4: VORBIS_COMMENT (last block: 0x84)
	var vc bytes.Buffer
	_ = binary.Write(&vc, binary.LittleEndian, uint32(8))
	vc.WriteString("filelens")
	_ = binary.Write(&vc, binary.LittleEndian, uint32(2))
	c1 := "TITLE=Starlight"
	_ = binary.Write(&vc, binary.LittleEndian, uint32(len(c1)))
	vc.WriteString(c1)
	c2 := "ARTIST=Muse"
	_ = binary.Write(&vc, binary.LittleEndian, uint32(len(c2)))
	vc.WriteString(c2)

	vcBytes := vc.Bytes()
	buf.Write([]byte{0x84, byte(len(vcBytes) >> 16), byte(len(vcBytes) >> 8), byte(len(vcBytes))})
	buf.Write(vcBytes)
	return buf.Bytes()
}

func buildSyntheticMP3() []byte {
	var body bytes.Buffer
	// ID3v2.3 TIT2 frame
	tit2Payload := append([]byte{3}, []byte("Midnight City")...)
	body.WriteString("TIT2")
	_ = binary.Write(&body, binary.BigEndian, uint32(len(tit2Payload)))
	body.Write([]byte{0, 0})
	body.Write(tit2Payload)

	// ID3v2.3 TPE1 frame
	tpe1Payload := append([]byte{3}, []byte("M83")...)
	body.WriteString("TPE1")
	_ = binary.Write(&body, binary.BigEndian, uint32(len(tpe1Payload)))
	body.Write([]byte{0, 0})
	body.Write(tpe1Payload)

	bodyBytes := body.Bytes()
	var out bytes.Buffer
	out.WriteString("ID3")
	out.Write([]byte{3, 0, 0}) // v2.3
	sz := len(bodyBytes)
	out.Write([]byte{byte((sz >> 21) & 0x7f), byte((sz >> 14) & 0x7f), byte((sz >> 7) & 0x7f), byte(sz & 0x7f)})
	out.Write(bodyBytes)

	// Append one valid MPEG1 Layer3 128kbps 44100Hz Stereo frame header: FF FB 90 00
	out.Write([]byte{0xff, 0xfb, 0x90, 0x00})
	out.Write(make([]byte, 400))
	return out.Bytes()
}

func TestParseFLAC(t *testing.T) {
	info, err := Parse("track.flac", buildSyntheticFLAC())
	if err != nil {
		t.Fatalf("Parse FLAC: %v", err)
	}
	if info.Format != "FLAC" || info.SampleRate != 44100 || info.Channels != 2 || info.BitsPerSample != 16 {
		t.Errorf("unexpected FLAC stream info: %+v", info)
	}
	if info.Tags["TITLE"] != "Starlight" || info.Tags["ARTIST"] != "Muse" {
		t.Errorf("unexpected FLAC tags: %+v", info.Tags)
	}
}

func TestParseMP3(t *testing.T) {
	info, err := Parse("song.mp3", buildSyntheticMP3())
	if err != nil {
		t.Fatalf("Parse MP3: %v", err)
	}
	if info.Format != "MP3" || info.BitrateKbps != 128 || info.SampleRate != 44100 || info.Channels != 2 {
		t.Errorf("unexpected MP3 stream info: %+v", info)
	}
	if info.Tags["TITLE"] != "Midnight City" || info.Tags["ARTIST"] != "M83" {
		t.Errorf("unexpected MP3 tags: %+v", info.Tags)
	}
}

func TestParseCoverArtFLACAndID3APIC(t *testing.T) {
	// 1. FLAC PICTURE metadata block (type 6)
	var pic bytes.Buffer
	_ = binary.Write(&pic, binary.BigEndian, uint32(3)) // Front cover
	mime := "image/png"
	_ = binary.Write(&pic, binary.BigEndian, uint32(len(mime)))
	pic.WriteString(mime)
	_ = binary.Write(&pic, binary.BigEndian, uint32(0)) // desc len
	_ = binary.Write(&pic, binary.BigEndian, uint32(1)) // width
	_ = binary.Write(&pic, binary.BigEndian, uint32(1)) // height
	_ = binary.Write(&pic, binary.BigEndian, uint32(24))
	_ = binary.Write(&pic, binary.BigEndian, uint32(0))
	imgBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	_ = binary.Write(&pic, binary.BigEndian, uint32(len(imgBytes)))
	pic.Write(imgBytes)

	info := &Info{Tags: make(map[string]string)}
	parseFLACPicture(pic.Bytes(), info)
	if info.CoverMIME != "image/png" || !bytes.Equal(info.CoverData, imgBytes) {
		t.Errorf("unexpected FLAC cover: mime=%q len=%d", info.CoverMIME, len(info.CoverData))
	}

	// 2. ID3v2 APIC frame (encoding 0, mime "image/jpeg\0", picType 3, desc "\0", data)
	var apic bytes.Buffer
	apic.WriteByte(0)
	apic.WriteString("image/jpeg\x00")
	apic.WriteByte(3)
	apic.WriteByte(0)
	jpgBytes := []byte{0xff, 0xd8, 0xff, 0xd9}
	apic.Write(jpgBytes)

	info2 := &Info{Tags: make(map[string]string)}
	parseID3APIC(apic.Bytes(), info2)
	if info2.CoverMIME != "image/jpeg" || !bytes.Equal(info2.CoverData, jpgBytes) {
		t.Errorf("unexpected ID3 APIC cover: mime=%q len=%d", info2.CoverMIME, len(info2.CoverData))
	}

	// 3. trimNulls and setIfEmpty helpers
	if got := trimNulls([]byte("abc\x00\x00 ")); got != "abc" {
		t.Errorf("trimNulls got %q, want abc", got)
	}
	setIfEmpty(info2.Tags, "TITLE", "First")
	setIfEmpty(info2.Tags, "TITLE", "Second")
	if info2.Tags["TITLE"] != "First" {
		t.Errorf("setIfEmpty overwrote existing tag: %q", info2.Tags["TITLE"])
	}
}
