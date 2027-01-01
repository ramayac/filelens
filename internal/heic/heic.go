package heic

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxMetaBoxBytes = 2 * 1024 * 1024 // 2 MiB cap for ISOBMFF meta box
	maxExifBytes    = 512 * 1024      // 512 KiB cap for embedded EXIF payload
	maxBoxesScanned = 512
	heicToolTimeout = 15 * time.Second
)

// Info holds pure-Go metadata extracted from an ISOBMFF HEIF/HEIC container.
type Info struct {
	Brand    string
	Width    int
	Height   int
	Rotation int    // counter-clockwise degrees (0, 90, 180, 270) from irot
	ExifData []byte // raw TIFF payload ("II" or "MM") when an Exif item is present
}

func isHEICBrand(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	switch string(b[:4]) {
	case "heic", "heix", "hevc", "hevx", "mif1", "msf1", "heif":
		return true
	}
	return false
}

// Sniff reports whether head starts with an ISOBMFF ftyp box carrying a HEIF/HEIC brand.
func Sniff(head []byte) bool {
	if len(head) < 16 || string(head[4:8]) != "ftyp" {
		return false
	}
	boxSize := int(binary.BigEndian.Uint32(head[0:4]))
	if boxSize < 16 {
		return false
	}
	limit := min(len(head), boxSize)
	if isHEICBrand(head[8:12]) {
		return true
	}
	for off := 16; off+4 <= limit; off += 4 {
		if isHEICBrand(head[off : off+4]) {
			return true
		}
	}
	return false
}

// Parse extracts brand, primary image dimensions (ispe), rotation (irot), and embedded
// TIFF EXIF bytes from a HEIF/HEIC file using io.ReaderAt without loading full pixel data.
func Parse(r io.ReaderAt, size int64) (*Info, error) {
	if r == nil || size < 16 {
		return nil, errors.New("not a HEIC file")
	}
	var head [64]byte
	hn, _ := r.ReadAt(head[:], 0)
	if !Sniff(head[:hn]) {
		return nil, errors.New("not a HEIC file")
	}
	info := &Info{
		Brand: strings.TrimSpace(string(head[8:12])),
	}

	var offset int64
	for scanned := 0; scanned < maxBoxesScanned && offset+8 <= size; scanned++ {
		var hdr [16]byte
		n, _ := r.ReadAt(hdr[:], offset)
		if n < 8 {
			break
		}
		boxSize := int64(binary.BigEndian.Uint32(hdr[0:4]))
		boxType := string(hdr[4:8])
		hdrLen := int64(8)
		if boxSize == 1 {
			if n < 16 {
				break
			}
			u64 := binary.BigEndian.Uint64(hdr[8:16])
			if u64 < 16 || u64 > math.MaxInt64 || int64(u64) > size-offset {
				break
			}
			boxSize = int64(u64)
			hdrLen = 16
		} else if boxSize == 0 {
			boxSize = size - offset
		}
		if boxSize < hdrLen || offset+boxSize > size {
			break
		}

		if boxType == "meta" {
			payloadSize := min(boxSize-hdrLen, maxMetaBoxBytes)
			if payloadSize > 4 {
				metaBuf := make([]byte, payloadSize)
				mn, _ := r.ReadAt(metaBuf, offset+hdrLen)
				parseMetaBox(metaBuf[:mn], r, size, info)
			}
			break
		}
		offset += boxSize
	}
	return info, nil
}

type ilocExtent struct {
	offset uint64
	length uint64
}

func parseMetaBox(data []byte, r io.ReaderAt, fileSize int64, info *Info) {
	// 'meta' is a FullBox: 4 bytes version+flags followed by child boxes.
	if len(data) <= 4 {
		return
	}
	children := data[4:]
	exifItemID := uint32(0)
	var ilocData []byte

	walkBoxes(children, 0, func(typ string, payload []byte) {
		switch typ {
		case "iprp":
			walkBoxes(payload, 0, func(subTyp string, subPayload []byte) {
				if subTyp == "ipco" {
					parseIPCO(subPayload, info)
				}
			})
		case "iinf":
			if id := findExifItemID(payload); id != 0 {
				exifItemID = id
			}
		case "iloc":
			ilocData = payload
		}
	})

	if exifItemID != 0 && len(ilocData) > 0 && fileSize > 0 {
		if ext, ok := findItemExtent(ilocData, exifItemID); ok && ext.length > 4 && ext.offset <= math.MaxInt64 {
			off := int64(ext.offset)
			if off < fileSize {
				readLen := min(fileSize-off, maxExifBytes)
				if ext.length <= math.MaxInt64 && int64(ext.length) < readLen {
					readLen = int64(ext.length)
				}
				if readLen > 4 {
					raw := make([]byte, readLen)
					n, _ := r.ReadAt(raw, off)
					info.ExifData = extractTIFFPayload(raw[:n])
				}
			}
		}
	}
}

func walkBoxes(buf []byte, depth int, fn func(typ string, payload []byte)) {
	if depth > 8 {
		return
	}
	off := 0
	for scanned := 0; scanned < maxBoxesScanned && off+8 <= len(buf); scanned++ {
		sz := int(binary.BigEndian.Uint32(buf[off : off+4]))
		typ := string(buf[off+4 : off+8])
		hdrLen := 8
		if sz == 1 {
			if off+16 > len(buf) {
				break
			}
			u64 := binary.BigEndian.Uint64(buf[off+8 : off+16])
			if u64 < 16 || u64 > math.MaxInt || int(u64) > len(buf)-off {
				break
			}
			sz = int(u64)
			hdrLen = 16
		} else if sz == 0 {
			sz = len(buf) - off
		}
		if sz < hdrLen || off+sz > len(buf) {
			break
		}
		fn(typ, buf[off+hdrLen:off+sz])
		off += sz
	}
}

func parseIPCO(buf []byte, info *Info) {
	walkBoxes(buf, 1, func(typ string, payload []byte) {
		switch typ {
		case "ispe":
			// FullBox (4) + width(4) + height(4)
			if len(payload) >= 12 {
				w := int(binary.BigEndian.Uint32(payload[4:8]))
				h := int(binary.BigEndian.Uint32(payload[8:12]))
				if w > 0 && h > 0 && int64(w)*int64(h) > int64(info.Width)*int64(info.Height) {
					info.Width = w
					info.Height = h
				}
			}
		case "irot":
			if len(payload) >= 1 {
				angle := int(payload[0]&0x03) * 90
				info.Rotation = angle
			}
		}
	})
}

func findExifItemID(iinf []byte) uint32 {
	// FullBox: version(1) + flags(3) + entry_count(2 if v0 else 4)
	if len(iinf) < 6 {
		return 0
	}
	version := iinf[0]
	off := 6
	if version > 0 {
		if len(iinf) < 8 {
			return 0
		}
		off = 8
	}
	var found uint32
	walkBoxes(iinf[off:], 1, func(typ string, payload []byte) {
		if found != 0 || typ != "infe" || len(payload) < 12 {
			return
		}
		v := payload[0]
		switch v {
		case 2:
			// version(1) flags(3) item_ID(2) protection(2) item_type(4)
			if string(payload[8:12]) == "Exif" {
				found = uint32(binary.BigEndian.Uint16(payload[4:6]))
			}
		case 3:
			// version(1) flags(3) item_ID(4) protection(2) item_type(4)
			if len(payload) >= 14 && string(payload[10:14]) == "Exif" {
				found = binary.BigEndian.Uint32(payload[4:8])
			}
		}
	})
	return found
}

func readUintN(buf []byte, off, size int) (uint64, int, bool) {
	if size == 0 {
		return 0, off, true
	}
	if off+size > len(buf) {
		return 0, off, false
	}
	var v uint64
	for i := 0; i < size; i++ {
		v = (v << 8) | uint64(buf[off+i])
	}
	return v, off + size, true
}

func findItemExtent(iloc []byte, targetID uint32) (ilocExtent, bool) {
	if len(iloc) < 8 {
		return ilocExtent{}, false
	}
	version := iloc[0]
	offSize := int(iloc[4] >> 4)
	lenSize := int(iloc[4] & 0x0f)
	baseSize := int(iloc[5] >> 4)
	idxSize := 0
	if version == 1 || version == 2 {
		idxSize = int(iloc[5] & 0x0f)
	}
	off := 6
	var itemCount uint64
	var ok bool
	if version < 2 {
		itemCount, off, ok = readUintN(iloc, off, 2)
	} else {
		itemCount, off, ok = readUintN(iloc, off, 4)
	}
	if !ok {
		return ilocExtent{}, false
	}
	maxItems := min(itemCount, uint64(maxBoxesScanned))
	for i := uint64(0); i < maxItems && off < len(iloc); i++ {
		var itemID uint64
		if version < 2 {
			itemID, off, ok = readUintN(iloc, off, 2)
		} else {
			itemID, off, ok = readUintN(iloc, off, 4)
		}
		if !ok {
			return ilocExtent{}, false
		}
		if version == 1 || version == 2 {
			if off+2 > len(iloc) {
				return ilocExtent{}, false
			}
			off += 2 // construction_method
		}
		if off+2 > len(iloc) {
			return ilocExtent{}, false
		}
		off += 2 // data_reference_index
		var baseOff uint64
		baseOff, off, ok = readUintN(iloc, off, baseSize)
		if !ok {
			return ilocExtent{}, false
		}
		var extCount uint64
		extCount, off, ok = readUintN(iloc, off, 2)
		if !ok {
			return ilocExtent{}, false
		}
		for e := uint64(0); e < min(extCount, 32); e++ {
			if version == 1 || version == 2 {
				_, off, ok = readUintN(iloc, off, idxSize)
				if !ok {
					return ilocExtent{}, false
				}
			}
			var extOff, extLen uint64
			extOff, off, ok = readUintN(iloc, off, offSize)
			if !ok {
				return ilocExtent{}, false
			}
			extLen, off, ok = readUintN(iloc, off, lenSize)
			if !ok {
				return ilocExtent{}, false
			}
			if itemID == uint64(targetID) && e == 0 {
				return ilocExtent{offset: baseOff + extOff, length: extLen}, true
			}
		}
	}
	return ilocExtent{}, false
}

// extractTIFFPayload locates the TIFF header ("II\x2a\x00" or "MM\x00\x2a") inside an ISOBMFF Exif item.
func extractTIFFPayload(raw []byte) []byte {
	if len(raw) < 12 {
		return nil
	}
	// Standard HEIF Exif item starts with 4-byte offset to TIFF header (often followed by "Exif\x00\x00").
	hdrOff := int(binary.BigEndian.Uint32(raw[0:4]))
	if start := 4 + hdrOff; start >= 4 && start+8 <= len(raw) {
		cand := raw[start:]
		if bytes.HasPrefix(cand, []byte("II\x2a\x00")) || bytes.HasPrefix(cand, []byte("MM\x00\x2a")) {
			return cand
		}
	}
	if idx := bytes.Index(raw, []byte("Exif\x00\x00")); idx >= 0 && idx+14 <= len(raw) {
		return raw[idx+6:]
	}
	return nil
}

// DecodeTool returns an available external HEIC-to-PNG decoder ("heif-convert", "heif-dec", or "sips"), or "".
func DecodeTool() string {
	for _, tool := range []string{"heif-convert", "heif-dec", "sips"} {
		if _, err := exec.LookPath(tool); err == nil {
			return tool
		}
	}
	return ""
}

// RenderPNG decodes heicPath into PNG bytes using an optional external decoder (heif-convert, heif-dec, or sips).
func RenderPNG(heicPath string) ([]byte, error) {
	tool := DecodeTool()
	if tool == "" {
		return nil, errors.New("HEIC visual preview requires heif-convert / heif-dec (libheif-examples) or sips (macOS)")
	}
	tmpDir, err := os.MkdirTemp("", "filelens-heic-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	outPNG := filepath.Join(tmpDir, "out.png")
	ctx, cancel := context.WithTimeout(context.Background(), heicToolTimeout)
	defer cancel()

	var cmd *exec.Cmd
	switch tool {
	case "heif-convert", "heif-dec":
		cmd = exec.CommandContext(ctx, tool, "-q", "90", heicPath, outPNG) // #nosec G204 -- fixed allowlisted HEIF decoder binary
	default: // sips (macOS built-in)
		cmd = exec.CommandContext(ctx, "sips", "-s", "format", "png", heicPath, "--out", outPNG) // #nosec G204 -- fixed macOS sips binary
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%s failed: %w (%s)", tool, err, strings.TrimSpace(string(out)))
	}
	return os.ReadFile(outPNG) // #nosec G304 -- outPNG inside freshly created 0700 MkdirTemp
}
