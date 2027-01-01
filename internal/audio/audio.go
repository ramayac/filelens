package audio

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/ramayac/filelens/internal/config"
	imageview "github.com/ramayac/filelens/internal/image"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/nav"
	"github.com/ramayac/filelens/internal/term"
)

// Info holds extracted audio stream properties, tags, and optional embedded cover art.
type Info struct {
	Name          string
	Format        string // "FLAC" or "MP3"
	SampleRate    int
	Channels      int
	BitsPerSample int
	BitrateKbps   int
	Duration      time.Duration
	Tags          map[string]string
	CoverMIME     string
	CoverData     []byte
}

// SniffFormat checks magic bytes / extension for FLAC or MP3.
func SniffFormat(filename string, head []byte) (string, bool) {
	if len(head) >= 4 && string(head[:4]) == "fLaC" {
		return "FLAC", true
	}
	if len(head) >= 3 && string(head[:3]) == "ID3" {
		return "MP3", true
	}
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == ".flac" {
		return "FLAC", true
	}
	if ext == ".mp3" {
		return "MP3", true
	}
	// Raw MPEG frame sync (0xFF 0xE0..0xFF)
	if len(head) >= 2 && head[0] == 0xff && (head[1]&0xe0) == 0xe0 && ext == "" {
		return "MP3", true
	}
	return "", false
}

const maxAudioTagBlockBytes = 16 * 1024 * 1024 // 16 MiB safety cap per metadata/cover block

// Parse extracts audio metadata from raw MP3 or FLAC bytes without decoding PCM audio.
func Parse(name string, data []byte) (*Info, error) {
	return ParseReaderAt(name, bytes.NewReader(data), int64(len(data)))
}

// ParseReaderAt extracts MP3 or FLAC stream properties, tags, and cover art via io.ReaderAt
// without reading PCM audio frames into memory (handles multi-hundred-MiB audio files in <1 ms).
func ParseReaderAt(name string, r io.ReaderAt, size int64) (*Info, error) {
	var head [16]byte
	n, _ := r.ReadAt(head[:], 0)
	format, ok := SniffFormat(name, head[:n])
	if !ok {
		return nil, fmt.Errorf("unsupported audio format: %s", name)
	}
	if format == "FLAC" {
		return parseFLACAt(name, r, size)
	}
	return parseMP3At(name, r, size)
}

func parseFLACAt(name string, r io.ReaderAt, size int64) (*Info, error) {
	var magic [4]byte
	if n, _ := r.ReadAt(magic[:], 0); n < 4 || string(magic[:]) != "fLaC" {
		return nil, fmt.Errorf("invalid FLAC magic")
	}
	info := &Info{
		Name:   name,
		Format: "FLAC",
		Tags:   make(map[string]string),
	}

	pos := int64(4)
	var hdrBuf [4]byte
	for pos+4 <= size {
		if n, _ := r.ReadAt(hdrBuf[:], pos); n < 4 {
			break
		}
		hdr := hdrBuf[0]
		isLast := (hdr & 0x80) != 0
		blockType := hdr & 0x7f
		blockLen := int64(hdrBuf[1])<<16 | int64(hdrBuf[2])<<8 | int64(hdrBuf[3])
		pos += 4
		if blockLen < 0 || pos+blockLen > size {
			break
		}

		// Only read metadata blocks we inspect; skip PADDING/SEEKTABLE/APPLICATION via offset arithmetic.
		if (blockType == 0 || blockType == 4 || blockType == 6) && blockLen <= maxAudioTagBlockBytes {
			block := make([]byte, blockLen)
			if n, _ := r.ReadAt(block, pos); int64(n) == blockLen {
				switch blockType {
				case 0: // STREAMINFO
					if len(block) >= 18 {
						sr := int(block[10])<<12 | int(block[11])<<4 | int(block[12])>>4
						ch := int((block[12]>>1)&0x07) + 1
						bps := (int(block[12]&0x01)<<4 | int(block[13]>>4)) + 1
						totalSamples := uint64(block[13]&0x0f)<<32 | uint64(binary.BigEndian.Uint32(block[14:18]))
						info.SampleRate = sr
						info.Channels = ch
						info.BitsPerSample = bps
						if sr > 0 && totalSamples > 0 {
							secs := float64(totalSamples) / float64(sr)
							info.Duration = time.Duration(secs * float64(time.Second))
							if secs > 0 {
								info.BitrateKbps = int((float64(size) * 8.0 / secs) / 1000.0)
							}
						}
					}
				case 4: // VORBIS_COMMENT
					parseVorbisComments(block, info.Tags)
				case 6: // PICTURE
					parseFLACPicture(block, info)
				}
			}
		}
		pos += blockLen
		if isLast {
			break
		}
	}
	return info, nil
}

func parseVorbisComments(block []byte, tags map[string]string) {
	if len(block) < 8 {
		return
	}
	vendorLen := int(binary.LittleEndian.Uint32(block[0:4]))
	pos := 4 + vendorLen
	if pos+4 > len(block) {
		return
	}
	count := int(binary.LittleEndian.Uint32(block[pos : pos+4]))
	pos += 4
	for i := 0; i < count && pos+4 <= len(block); i++ {
		cLen := int(binary.LittleEndian.Uint32(block[pos : pos+4]))
		pos += 4
		if cLen < 0 || pos+cLen > len(block) {
			break
		}
		kv := string(block[pos : pos+cLen])
		pos += cLen
		if eq := strings.IndexByte(kv, '='); eq > 0 {
			k := strings.ToUpper(strings.TrimSpace(kv[:eq]))
			v := strings.TrimSpace(kv[eq+1:])
			tags[k] = v
		}
	}
}

func parseFLACPicture(block []byte, info *Info) {
	if len(block) < 32 {
		return
	}
	pos := 4 // skip picture type
	mimeLen := int(binary.BigEndian.Uint32(block[pos : pos+4]))
	pos += 4
	if pos+mimeLen+4 > len(block) {
		return
	}
	info.CoverMIME = string(block[pos : pos+mimeLen])
	pos += mimeLen

	descLen := int(binary.BigEndian.Uint32(block[pos : pos+4]))
	pos += 4 + descLen + 16 // skip description + width/height/depth/colors
	if pos+4 > len(block) {
		return
	}
	picLen := int(binary.BigEndian.Uint32(block[pos : pos+4]))
	pos += 4
	if picLen > 0 && pos+picLen <= len(block) && len(info.CoverData) == 0 {
		info.CoverData = block[pos : pos+picLen]
	}
}

var id3v2FrameNames = map[string]string{
	"TIT2": "TITLE", "TT2": "TITLE",
	"TPE1": "ARTIST", "TP1": "ARTIST",
	"TALB": "ALBUM", "TAL": "ALBUM",
	"TPE2": "ALBUMARTIST",
	"TRCK": "TRACKNUMBER", "TRK": "TRACKNUMBER",
	"TDRC": "DATE", "TYER": "DATE", "TYE": "DATE",
	"TCON": "GENRE", "TCO": "GENRE",
	"COMM": "COMMENT",
}

var mpeg1L3Bitrates = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
var mpeg1SampleRates = [4]int{44100, 48000, 32000, 0}

func parseMP3At(name string, r io.ReaderAt, size int64) (*Info, error) {
	info := &Info{
		Name:   name,
		Format: "MP3",
		Tags:   make(map[string]string),
	}

	audioStart := int64(0)
	// 1. ID3v2 header
	var id3Hdr [10]byte
	if n, _ := r.ReadAt(id3Hdr[:], 0); n == 10 && string(id3Hdr[:3]) == "ID3" {
		verMajor := id3Hdr[3]
		tagSize := int64(syncsafe32(id3Hdr[6:10]))
		end := min(10+tagSize, size)
		audioStart = end
		readTagLen := min(end-10, maxAudioTagBlockBytes)
		if readTagLen > 0 {
			tagBuf := make([]byte, readTagLen)
			if tn, _ := r.ReadAt(tagBuf, 10); tn > 0 {
				parseID3v2Frames(tagBuf[:tn], verMajor, info)
			}
		}
	}

	// 2. ID3v1 fallback (last 128 bytes)
	if size >= 128 {
		var v1 [128]byte
		if n, _ := r.ReadAt(v1[:], size-128); n == 128 && string(v1[:3]) == "TAG" {
			setIfEmpty(info.Tags, "TITLE", trimNulls(v1[3:33]))
			setIfEmpty(info.Tags, "ARTIST", trimNulls(v1[33:63]))
			setIfEmpty(info.Tags, "ALBUM", trimNulls(v1[63:93]))
			setIfEmpty(info.Tags, "DATE", trimNulls(v1[93:97]))
			setIfEmpty(info.Tags, "COMMENT", trimNulls(v1[97:125]))
		}
	}

	// 3. Scan for first valid MPEG frame header (up to 4 KB past ID3v2)
	if audioStart < size {
		scanLen := min(int64(4096), size-audioStart)
		scanBuf := make([]byte, scanLen)
		sn, _ := r.ReadAt(scanBuf, audioStart)
		for i := 0; i+4 <= sn; i++ {
			if scanBuf[i] == 0xff && (scanBuf[i+1]&0xe0) == 0xe0 {
				ver := (scanBuf[i+1] >> 3) & 0x03
				layer := (scanBuf[i+1] >> 1) & 0x03
				brIdx := (scanBuf[i+2] >> 4) & 0x0f
				srIdx := (scanBuf[i+2] >> 2) & 0x03
				chMode := (scanBuf[i+3] >> 6) & 0x03
				if ver == 3 && layer == 1 && brIdx > 0 && brIdx < 15 && srIdx < 3 {
					info.BitrateKbps = mpeg1L3Bitrates[brIdx]
					info.SampleRate = mpeg1SampleRates[srIdx]
					if chMode == 3 {
						info.Channels = 1
					} else {
						info.Channels = 2
					}
					audioBytes := size - audioStart
					if info.BitrateKbps > 0 && audioBytes > 0 {
						secs := float64(audioBytes*8) / float64(int64(info.BitrateKbps)*1000)
						info.Duration = time.Duration(secs * float64(time.Second))
					}
					break
				}
			}
		}
	}

	return info, nil
}

func parseID3v2Frames(body []byte, verMajor byte, info *Info) {
	pos := 0
	for pos < len(body) {
		if body[pos] == 0 {
			break
		}
		var frameID string
		var frameSize int
		var hdrSize int
		if verMajor == 2 {
			if pos+6 > len(body) {
				break
			}
			frameID = string(body[pos : pos+3])
			frameSize = int(body[pos+3])<<16 | int(body[pos+4])<<8 | int(body[pos+5])
			hdrSize = 6
		} else {
			if pos+10 > len(body) {
				break
			}
			frameID = string(body[pos : pos+4])
			if verMajor == 4 {
				frameSize = syncsafe32(body[pos+4 : pos+8])
			} else {
				frameSize = int(binary.BigEndian.Uint32(body[pos+4 : pos+8]))
			}
			hdrSize = 10
		}
		pos += hdrSize
		if frameSize <= 0 || pos+frameSize > len(body) {
			break
		}
		payload := body[pos : pos+frameSize]
		pos += frameSize

		if frameID == "APIC" && len(payload) > 4 && len(info.CoverData) == 0 {
			parseID3APIC(payload, info)
			continue
		}
		if key, ok := id3v2FrameNames[frameID]; ok && len(payload) > 1 {
			val := decodeID3Text(payload)
			if val != "" {
				info.Tags[key] = val
			}
		}
	}
}

func parseID3APIC(payload []byte, info *Info) {
	enc := payload[0]
	rest := payload[1:]
	nul := bytes.IndexByte(rest, 0)
	if nul < 0 || nul+2 >= len(rest) {
		return
	}
	info.CoverMIME = string(rest[:nul])
	rest = rest[nul+2:] // skip MIME NUL + picture type byte
	// Skip description (NUL-terminated; double-NUL for UTF-16)
	if enc == 1 || enc == 2 {
		for i := 0; i+1 < len(rest); i += 2 {
			if rest[i] == 0 && rest[i+1] == 0 {
				info.CoverData = rest[i+2:]
				return
			}
		}
	} else {
		if dNul := bytes.IndexByte(rest, 0); dNul >= 0 && dNul+1 < len(rest) {
			info.CoverData = rest[dNul+1:]
		}
	}
}

func decodeID3Text(payload []byte) string {
	enc := payload[0]
	raw := payload[1:]
	switch enc {
	case 0, 3: // ISO-8859-1 or UTF-8
		return strings.TrimSpace(strings.TrimRight(string(raw), "\x00"))
	case 1, 2: // UTF-16 (with or without BOM)
		if len(raw) < 2 {
			return ""
		}
		bo := binary.ByteOrder(binary.BigEndian)
		if raw[0] == 0xff && raw[1] == 0xfe {
			bo = binary.LittleEndian
			raw = raw[2:]
		} else if raw[0] == 0xfe && raw[1] == 0xff {
			bo = binary.BigEndian
			raw = raw[2:]
		}
		u16 := make([]uint16, 0, len(raw)/2)
		for i := 0; i+1 < len(raw); i += 2 {
			v := bo.Uint16(raw[i : i+2])
			if v == 0 {
				break
			}
			u16 = append(u16, v)
		}
		return strings.TrimSpace(string(utf16.Decode(u16)))
	default:
		return strings.TrimSpace(strings.TrimRight(string(raw), "\x00"))
	}
}

func syncsafe32(b []byte) int {
	return int(b[0]&0x7f)<<21 | int(b[1]&0x7f)<<14 | int(b[2]&0x7f)<<7 | int(b[3]&0x7f)
}

func trimNulls(b []byte) string {
	return strings.TrimSpace(strings.TrimRight(string(b), "\x00 "))
}

func setIfEmpty(m map[string]string, k, v string) {
	if v != "" && m[k] == "" {
		m[k] = v
	}
}

// Run displays an interactive audio card with embedded cover art (if present), tags, and stream specs.
func Run(tty *term.TTY, info *Info, cfg config.Config, multiFile bool) (nav.BrowseAction, error) {
	theme := lang.GetTheme(cfg.Theme)
	scr := term.NewScreen(tty.Out())
	showHelp := false
	statusMsg := ""

	var coverImg image.Image
	if len(info.CoverData) > 0 {
		coverImg, _, _ = imageview.DecodeSafe(info.CoverData)
	}

	var textLines []string
	textLines = append(textLines, fmt.Sprintf("File:       %s", filepath.Base(info.Name)))
	textLines = append(textLines, fmt.Sprintf("Format:     %s", info.Format))
	if info.Duration > 0 {
		textLines = append(textLines, fmt.Sprintf("Duration:   %s", info.Duration.Truncate(time.Millisecond)))
	}
	if info.SampleRate > 0 {
		textLines = append(textLines, fmt.Sprintf("SampleRate: %d Hz", info.SampleRate))
	}
	if info.BitsPerSample > 0 {
		textLines = append(textLines, fmt.Sprintf("BitDepth:   %d-bit", info.BitsPerSample))
	}
	if info.Channels > 0 {
		textLines = append(textLines, fmt.Sprintf("Channels:   %d", info.Channels))
	}
	if info.BitrateKbps > 0 {
		textLines = append(textLines, fmt.Sprintf("Bitrate:    %d kbps", info.BitrateKbps))
	}
	if len(info.Tags) > 0 {
		textLines = append(textLines, "")
		textLines = append(textLines, "── Tags ─────────────────────────")
		for _, k := range slices.Sorted(maps.Keys(info.Tags)) {
			textLines = append(textLines, fmt.Sprintf("%-12s %s", k+":", info.Tags[k]))
		}
	}

	render := func() error {
		w, h := tty.Size()
		bodyH := max(h-1, 1)

		var artLines []string
		if coverImg != nil && !cfg.NoColor && w >= 50 {
			artLines = imageview.RenderHalfBlock(coverImg, min(w/3, 30), min(bodyH-2, 15))
		}

		scr.BeginFrame()
		dst := scr.Buf()
		dst.WriteString(term.ClearScreen)

		for row := 0; row < bodyH; row++ {
			if len(artLines) > 0 {
				if row < len(artLines) {
					dst.WriteByte(' ')
					dst.WriteString(artLines[row])
					dst.WriteString("  ")
				} else {
					dst.WriteString(strings.Repeat(" ", min(w/3, 30)+3))
				}
			} else {
				dst.WriteString(" ")
			}
			if row < len(textLines) {
				dst.WriteString(textLines[row])
			}
			dst.WriteString(term.ClearEOL + "\r\n")
		}

		hints := "?:help  y:copy  q:quit"
		if cfg.Browse {
			hints = "?:help  ◀/▶:sibling  Home/u:dir  y:copy  q:quit"
		}
		if multiFile {
			hints = "{/}:file  " + hints
		}
		status := fmt.Sprintf(" AUDIO: %s (%s) │ %s", filepath.Base(info.Name), info.Format, hints)
		if statusMsg != "" {
			status = " " + statusMsg
		}
		term.WriteBar(dst, status, w, theme.StatusBar, cfg.NoColor)
		if showHelp {
			helpLines := []string{
				"y                Copy file path (OSC 52)",
				"← / →            Prev / next sibling (Browse Mode)",
				"Home / u         Parent folder (Browse Mode)",
			}
			if multiFile {
				helpLines = append(helpLines, "{ / }            Prev / next CLI file")
			}
			helpLines = append(helpLines, "P                Open Plugins & Mods drawer")
			helpLines = append(helpLines, "q / Esc          Quit")
			term.RenderOverlay(dst, w, h, "Audio Card Help", helpLines, "Press ?, Esc, or q to close", cfg.NoColor)
		}
		return scr.EndFrame()
	}

	if err := render(); err != nil {
		return nav.BrowseQuit, err
	}
	keyCh := tty.Keys()
	resizeCh := tty.ResizeCh()
	for {
		select {
		case <-resizeCh:
			if err := render(); err != nil {
				return nav.BrowseQuit, err
			}
		case ev, ok := <-keyCh:
			if !ok {
				return nav.BrowseQuit, nil
			}
			statusMsg = ""
			if showHelp {
				if ev.Kind == term.KeyCtrlC {
					return nav.BrowseQuit, nil
				}
				showHelp = false
				if err := render(); err != nil {
					return nav.BrowseQuit, err
				}
				continue
			}
			if act, ok := nav.MatchBrowseKey(ev, cfg.Browse, multiFile, true); ok {
				return act, nil
			}
			if ev.Kind == term.KeyRune {
				switch ev.Rune {
				case '?':
					showHelp = true
					_ = render()
				case 'y':
					_ = term.CopyOSC52(tty.Out(), info.Name)
					statusMsg = "copied path: " + filepath.Base(info.Name)
					_ = render()
				}
			}
		}
	}
}
