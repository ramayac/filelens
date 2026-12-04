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
