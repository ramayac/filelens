package meta

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ramayac/filelens/internal/archive"
	"github.com/ramayac/filelens/internal/audio"
	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/epub"
	imageview "github.com/ramayac/filelens/internal/image"
	"github.com/ramayac/filelens/internal/lang"
	pdfview "github.com/ramayac/filelens/internal/pdf"
	"github.com/ramayac/filelens/internal/torrent"
	_ "golang.org/x/image/webp"
)

// Info is the unified metadata structure returned for every supported file type.
type Info struct {
	File       string            `json:"file"`
	Format     string            `json:"format"`
	FileSize   int64             `json:"file_size"`
	ModTime    string            `json:"mod_time,omitempty"`
	Properties map[string]string `json:"properties,omitempty"`
	Tags       map[string]string `json:"tags,omitempty"`
}

const (
	maxJPEGHeaderRead = 512 * 1024      // 512 KiB covers JPEG SOI + APP1 EXIF before SOS
	maxPNGMetaRead    = 8 * 1024 * 1024 // 8 MiB covers IHDR/pHYs/tEXt/zTXt/iTXt/eXIf chunks
	maxTorrentRead    = 16 * 1024 * 1024
)

// EnrichTarget describes the inspected source passed to metadata enrichers.
// DiskPath is non-empty only when the target exists as a regular file on disk;
// Data holds the full in-memory payload when extracted from memory, stdin, or a stream;
// Head holds leading magic bytes (up to 8 KiB on disk, or Data in memory).
type EnrichTarget struct {
	Name     string
	DiskPath string
	Head     []byte
	Data     []byte
}

// ExtractOptions controls plugin-gated metadata extraction and post-extraction enrichers.
type ExtractOptions struct {
	IsEnabled func(pluginID string) bool
	Enrichers []func(t EnrichTarget, info *Info)
}

func (o ExtractOptions) enabled(id string) bool {
	if o.IsEnabled == nil {
		return true
	}
	return o.IsEnabled(id)
}

func (o ExtractOptions) runEnrichers(t EnrichTarget, info *Info) *Info {
	for _, fn := range o.Enrichers {
		if fn != nil {
			fn(t, info)
		}
	}
	return info
}

// Extract inspects path (and optional pre-read bytes) and builds a unified Info.
// For files on disk (data == nil), it uses io.ReaderAt / header reads / mmap so large
// archives, books, PDFs, media, and logs are inspected without loading 64 MiB into RAM.
func Extract(path string, data []byte, reg *lang.Registry) (*Info, error) {
	return ExtractWithOptions(path, data, reg, ExtractOptions{})
}

// ExtractWithOptions inspects path like Extract while honoring enabled plugins and enrichers.
func ExtractWithOptions(path string, data []byte, reg *lang.Registry, opts ExtractOptions) (*Info, error) {
	if path != "" && data == nil {
		return extractFromDisk(path, reg, opts)
	}
	info := &Info{
		File:       path,
		FileSize:   int64(len(data)),
		Properties: make(map[string]string),
		Tags:       make(map[string]string),
	}
	et := EnrichTarget{
		Name: path,
		Head: data,
		Data: data,
	}
	if opts.enabled("archive") && archive.IsISOAt(bytes.NewReader(data)) {
		if listing, err := archive.FromISOBytes(path, data); err == nil {
			return opts.runEnrichers(et, isoMetaInfo(path, info.FileSize, "", listing)), nil
		}
	}
	if opts.enabled("torrent") && torrent.Sniff(path, data) {
		if ti, err := torrent.Parse(data); err == nil {
			fillTorrentMeta(info, ti)
			return opts.runEnrichers(et, info), nil
		}
	}
	if opts.enabled("pdf") && pdfview.Sniff(data) {
		if doc, err := pdfview.ParseReaderAt(path, bytes.NewReader(data), int64(len(data)), false); err == nil {
			fillPDFMeta(info, doc)
			return opts.runEnrichers(et, info), nil
		}
	}
	if opts.enabled("audio") {
		if _, ok := audio.SniffFormat(path, data); ok {
			if ai, err := audio.Parse(path, data); err == nil {
				fillAudioMeta(info, ai)
				return opts.runEnrichers(et, info), nil
			}
		}
	}
	if opts.enabled("image") {
		if imgFmt, ok := imageview.SniffFormat(data); ok {
			info.Format = imgFmt
			extractImageMeta(imgFmt, data, info, opts.enabled("exif_meta"))
			return opts.runEnrichers(et, info), nil
		}
	}
	if opts.enabled("epub") && epub.Sniff(path, data) {
		if book, err := epub.ParseReaderAt(path, bytes.NewReader(data), int64(len(data)), false); err == nil {
			fillEPUBMeta(info, book)
			return opts.runEnrichers(et, info), nil
		}
	}
	if opts.enabled("archive") && archive.IsZip(data) {
		if listing, err := archive.FromBytes(path, data); err == nil {
			fillZipMeta(info, listing)
			return opts.runEnrichers(et, info), nil
		}
	}
	fillBufferMeta(path, buffer.FromBytes(path, data), reg, info)
	return opts.runEnrichers(et, info), nil
}

func extractFromDisk(path string, reg *lang.Registry, opts ExtractOptions) (*Info, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	modTime := fi.ModTime().UTC().Format(time.RFC3339)
	if fi.IsDir() {
		return extractDirMeta(path, modTime)
	}
	if err := buffer.ValidatePathMode(path, fi); err != nil {
		return nil, err
	}
	fileSize := fi.Size()
	if filepath.Clean(path) == "/dev/null" && fi.Mode()&os.ModeCharDevice != 0 {
		return &Info{
			File:       path,
			Format:     "Plain Text",
			FileSize:   0,
			ModTime:    modTime,
			Properties: map[string]string{"lines": "0", "line_endings": "None"},
		}, nil
	}

	info := &Info{
		File:       path,
		FileSize:   fileSize,
		ModTime:    modTime,
		Properties: make(map[string]string),
		Tags:       make(map[string]string),
	}

	if fi.Mode().IsRegular() {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()

		var headBuf [8192]byte
		hn, _ := f.ReadAt(headBuf[:], 0)
		head := headBuf[:hn]
		et := EnrichTarget{
			Name:     path,
			DiskPath: path,
			Head:     head,
		}

		if opts.enabled("archive") && archive.IsISOAt(f) {
			if listing, err := archive.OpenISO(path); err == nil {
				defer listing.Close()
				return opts.runEnrichers(et, isoMetaInfo(path, fileSize, modTime, listing)), nil
			}
		}

		if opts.enabled("torrent") && torrent.Sniff(path, head) {
			raw, err := io.ReadAll(io.LimitReader(f, maxTorrentRead))
			if err == nil {
				if ti, err := torrent.Parse(raw); err == nil {
					fillTorrentMeta(info, ti)
					return opts.runEnrichers(et, info), nil
				}
			}
		}
		if opts.enabled("pdf") && pdfview.Sniff(head) {
			if doc, err := pdfview.ParseReaderAt(path, f, fileSize, false); err == nil {
				if opts.enabled("pdf_visual") {
					pdfview.EnrichFromPoppler(path, doc)
				}
				fillPDFMeta(info, doc)
				return opts.runEnrichers(et, info), nil
			}
		}
		if opts.enabled("audio") {
			if _, ok := audio.SniffFormat(path, head); ok {
				if ai, err := audio.ParseReaderAt(path, f, fileSize); err == nil {
					fillAudioMeta(info, ai)
					return opts.runEnrichers(et, info), nil
				}
			}
		}
		if opts.enabled("image") {
			if imgFmt, ok := imageview.SniffFormat(head); ok {
				info.Format = imgFmt
				limit := int64(maxJPEGHeaderRead)
				if imgFmt == "PNG" {
					limit = maxPNGMetaRead
				}
				if raw, err := io.ReadAll(io.LimitReader(f, limit)); err == nil {
					extractImageMeta(imgFmt, raw, info, opts.enabled("exif_meta"))
					return opts.runEnrichers(et, info), nil
				}
			}
		}
		if opts.enabled("epub") && epub.Sniff(path, head) {
			if book, err := epub.ParseReaderAt(path, f, fileSize, false); err == nil {
				fillEPUBMeta(info, book)
				return opts.runEnrichers(et, info), nil
			}
		}
		if opts.enabled("archive") && archive.IsZip(head) {
			if listing, err := archive.Open(path); err == nil {
				defer listing.Close()
				fillZipMeta(info, listing)
				return opts.runEnrichers(et, info), nil
			}
		}
	}

	buf, err := buffer.OpenFile(path)
	if err != nil {
		return nil, err
	}
	defer buf.Close()
	if !fi.Mode().IsRegular() {
		info.FileSize = buf.Size()
	}
	fillBufferMeta(path, buf, reg, info)
	var firstHead []byte
	if buf.LineCount() > 0 {
		firstHead = buf.Line(0)
	}
	et := EnrichTarget{Name: path, Head: firstHead}
	if fi.Mode().IsRegular() {
		et.DiskPath = path
	} else {
		et.Data = buf.Bytes()
	}
	return opts.runEnrichers(et, info), nil
}

func extractDirMeta(path, modTime string) (*Info, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	truncated := false
	if len(entries) > archive.MaxEntries {
		entries = entries[:archive.MaxEntries]
		truncated = true
	}
	var dirs, files, symlinks int
	var totalBytes int64
	statFiles := len(entries) <= 10_000
	for _, de := range entries {
		typ := de.Type()
		switch {
		case de.IsDir():
			dirs++
		case typ&os.ModeSymlink != 0:
			symlinks++
		default:
			files++
			if statFiles {
				if fi, err := de.Info(); err == nil {
					totalBytes += fi.Size()
				}
			}
		}
	}
	props := map[string]string{
		"entries": strconv.Itoa(len(entries)),
		"dirs":    strconv.Itoa(dirs),
		"files":   strconv.Itoa(files),
	}
	if symlinks > 0 {
		props["symlinks"] = strconv.Itoa(symlinks)
	}
	if truncated {
		props["truncated"] = "true"
	}
	return &Info{
		File:       path,
		Format:     "Directory",
		FileSize:   totalBytes,
		ModTime:    modTime,
		Properties: props,
	}, nil
}

func fillTorrentMeta(info *Info, ti *torrent.Info) {
	info.Format = "Torrent"
	info.Properties["info_hash"] = ti.InfoHash
	info.Properties["total_size"] = archive.HumanSize(uint64(max(ti.TotalSize, 0)))
	info.Properties["files"] = strconv.Itoa(len(ti.Files))
	if ti.PieceLength > 0 {
		info.Properties["piece_length"] = archive.HumanSize(uint64(ti.PieceLength))
		info.Properties["pieces"] = strconv.Itoa(ti.PieceCount)
	}
	if ti.Private {
		info.Properties["private"] = "true"
	}
	if ti.Name != "" {
		info.Tags["name"] = ti.Name
	}
	if ti.Announce != "" {
		info.Tags["announce"] = ti.Announce
	}
	if ti.Comment != "" {
		info.Tags["comment"] = ti.Comment
	}
	if ti.CreatedBy != "" {
		info.Tags["created_by"] = ti.CreatedBy
	}
}

func fillPDFMeta(info *Info, doc *pdfview.Document) {
	info.Format = "PDF"
	info.Properties["pages"] = strconv.Itoa(doc.NumPages)
	if doc.Version != "" {
		info.Properties["pdf_version"] = doc.Version
	}
	maps.Copy(info.Tags, doc.Tags)
}

func fillAudioMeta(info *Info, ai *audio.Info) {
	info.Format = ai.Format
	if ai.Duration > 0 {
		info.Properties["duration"] = ai.Duration.Truncate(time.Millisecond).String()
	}
	if ai.SampleRate > 0 {
		info.Properties["sample_rate"] = fmt.Sprintf("%d Hz", ai.SampleRate)
	}
	if ai.BitsPerSample > 0 {
		info.Properties["bit_depth"] = fmt.Sprintf("%d-bit", ai.BitsPerSample)
	}
	if ai.Channels > 0 {
		info.Properties["channels"] = strconv.Itoa(ai.Channels)
	}
	if ai.BitrateKbps > 0 {
		info.Properties["bitrate"] = fmt.Sprintf("%d kbps", ai.BitrateKbps)
	}
	if len(ai.CoverData) > 0 {
		info.Properties["cover_art"] = fmt.Sprintf("%s (%s)", ai.CoverMIME, archive.HumanSize(uint64(len(ai.CoverData))))
	}
	maps.Copy(info.Tags, ai.Tags)
}

func fillEPUBMeta(info *Info, book *epub.Book) {
	info.Format = "EPUB"
	info.Properties["chapters"] = strconv.Itoa(len(book.Chapters))
	if len(book.CoverData) > 0 {
		info.Properties["cover_art"] = fmt.Sprintf("%s (%s)", book.CoverMIME, archive.HumanSize(uint64(len(book.CoverData))))
	}
	maps.Copy(info.Tags, book.Tags)
}

func fillZipMeta(info *Info, listing *archive.Listing) {
	info.Format = "ZIP"
	info.Properties["entries"] = strconv.Itoa(listing.TotalEntries)
	info.Properties["uncompressed_size"] = archive.HumanSize(listing.TotalRaw)
	info.Properties["compressed_size"] = archive.HumanSize(listing.TotalCompressed)
	if listing.TotalRaw > 0 {
		ratio := 100.0 - (float64(listing.TotalCompressed)*100.0)/float64(listing.TotalRaw)
		info.Properties["compression_ratio"] = fmt.Sprintf("%.1f%%", ratio)
	}
	if listing.Truncated {
		info.Properties["truncated"] = "true"
	}
	if listing.Comment != "" {
		info.Tags["comment"] = listing.Comment
	}
}

func fillBufferMeta(path string, buf *buffer.Buffer, reg *lang.Registry, info *Info) {
	if buf.IsBinary() {
		info.Format = "Binary"
		return
	}
	var firstLine []byte
	if buf.LineCount() > 0 {
		firstLine = buf.Line(0)
	}
	detected := lang.Language(lang.Plain{})
	if reg != nil {
		detected = reg.Detect(path, firstLine)
	}
	info.Format = detected.Name()
	info.Properties["lines"] = strconv.Itoa(buf.LineCount())
	info.Properties["line_endings"] = buf.LineEnding()
}

func extractImageMeta(imgFmt string, data []byte, info *Info, parseExif bool) {
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		info.Properties["dimensions"] = fmt.Sprintf("%dx%d", cfg.Width, cfg.Height)
	}
	if !parseExif {
		return
	}
	switch imgFmt {
	case "PNG":
		parsePNGChunks(data, info)
	case "JPEG":
		parseJPEGExif(data, info)
	}
}

func parsePNGChunks(data []byte, info *Info) {
	if len(data) < 8 {
		return
	}
	pos := 8
	for pos+12 <= len(data) {
		cLen := int(binary.BigEndian.Uint32(data[pos : pos+4]))
		cType := string(data[pos+4 : pos+8])
		pos += 8
		if cLen < 0 || pos+cLen+4 > len(data) {
			break
		}
		chunk := data[pos : pos+cLen]
		pos += cLen + 4 // skip CRC

		switch cType {
		case "IHDR":
			if len(chunk) >= 10 {
				info.Properties["bit_depth"] = strconv.Itoa(int(chunk[8]))
				info.Properties["color_type"] = pngColorType(chunk[9])
			}
		case "pHYs":
			if len(chunk) >= 9 && chunk[8] == 1 {
				px := binary.BigEndian.Uint32(chunk[0:4])
				py := binary.BigEndian.Uint32(chunk[4:8])
				info.Properties["dpi"] = fmt.Sprintf("%dx%d", int(float64(px)*0.0254+0.5), int(float64(py)*0.0254+0.5))
			}
		case "tEXt":
			if nul := bytes.IndexByte(chunk, 0); nul > 0 {
				info.Tags[string(chunk[:nul])] = string(chunk[nul+1:])
			}
		case "zTXt":
			if nul := bytes.IndexByte(chunk, 0); nul > 0 && nul+2 < len(chunk) {
				if zr, err := zlib.NewReader(bytes.NewReader(chunk[nul+2:])); err == nil {
					if raw, err := io.ReadAll(io.LimitReader(zr, 65536)); err == nil {
						info.Tags[string(chunk[:nul])] = string(raw)
					}
					_ = zr.Close()
				}
			}
		case "iTXt":
			if nul := bytes.IndexByte(chunk, 0); nul > 0 && nul+3 < len(chunk) {
				key := string(chunk[:nul])
				compFlag := chunk[nul+1]
				rest := chunk[nul+3:]
				if n1 := bytes.IndexByte(rest, 0); n1 >= 0 {
					rest = rest[n1+1:]
					if n2 := bytes.IndexByte(rest, 0); n2 >= 0 {
						rest = rest[n2+1:]
						if compFlag == 0 {
							info.Tags[key] = string(rest)
						}
					}
				}
			}
		case "eXIf":
			parseTIFFExif(chunk, info)
		}
	}
}

func pngColorType(ct byte) string {
	switch ct {
	case 0:
		return "Grayscale"
	case 2:
		return "RGB"
	case 3:
		return "Indexed"
	case 4:
		return "Grayscale+Alpha"
	case 6:
		return "RGBA"
	default:
		return strconv.Itoa(int(ct))
	}
}

func parseJPEGExif(data []byte, info *Info) {
	pos := 2
	for pos+4 <= len(data) {
		if data[pos] != 0xff {
			break
		}
		marker := data[pos+1]
		if marker == 0xda || marker == 0xd9 { // SOS or EOI
			break
		}
		segLen := int(binary.BigEndian.Uint16(data[pos+2 : pos+4]))
		if segLen < 2 || pos+2+segLen > len(data) {
			break
		}
		seg := data[pos+4 : pos+2+segLen]
		if marker == 0xe1 && len(seg) > 6 && string(seg[:6]) == "Exif\x00\x00" {
			parseTIFFExif(seg[6:], info)
		}
		pos += 2 + segLen
	}
}

var exifTagNames = map[uint16]string{
	0x010f: "Make",
	0x0110: "Model",
	0x0112: "Orientation",
	0x0131: "Software",
	0x0132: "DateTime",
	0x829a: "ExposureTime",
	0x829d: "FNumber",
	0x8827: "ISO",
	0x9003: "DateTimeOriginal",
	0x920a: "FocalLength",
	0xa434: "LensModel",
}

func parseTIFFExif(tiff []byte, info *Info) {
	if len(tiff) < 8 {
		return
	}
	var bo binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return
	}
	if bo.Uint16(tiff[2:4]) != 42 {
		return
	}
	ifd0Off := int(bo.Uint32(tiff[4:8]))
	exifSubOff := readIFD(tiff, bo, ifd0Off, info)
	if exifSubOff > 0 {
		readIFD(tiff, bo, exifSubOff, info)
	}
}

func readIFD(tiff []byte, bo binary.ByteOrder, off int, info *Info) int {
	if off < 0 || off+2 > len(tiff) {
		return 0
	}
	count := int(bo.Uint16(tiff[off : off+2]))
	pos := off + 2
	exifSub := 0
	for i := 0; i < count && pos+12 <= len(tiff); i++ {
		tag := bo.Uint16(tiff[pos : pos+2])
		typ := bo.Uint16(tiff[pos+2 : pos+4])
		cnt := int(bo.Uint32(tiff[pos+4 : pos+8]))
		valBytes := tiff[pos+8 : pos+12]
		pos += 12

		if tag == 0x8769 { // ExifIFDPointer
			exifSub = int(bo.Uint32(valBytes))
			continue
		}
		name, ok := exifTagNames[tag]
		if !ok {
			continue
		}
		switch typ {
		case 2: // ASCII string
			var raw []byte
			if cnt <= 4 {
				raw = valBytes[:cnt]
			} else {
				vOff := int(bo.Uint32(valBytes))
				if vOff >= 0 && vOff+cnt <= len(tiff) {
					raw = tiff[vOff : vOff+cnt]
				}
			}
			s := strings.TrimSpace(strings.TrimRight(string(raw), "\x00"))
			if s != "" {
				info.Tags[name] = s
			}
		case 3: // SHORT
			info.Tags[name] = strconv.Itoa(int(bo.Uint16(valBytes[:2])))
		case 4: // LONG
			info.Tags[name] = strconv.FormatUint(uint64(bo.Uint32(valBytes)), 10)
		case 5: // RATIONAL
			vOff := int(bo.Uint32(valBytes))
			if vOff >= 0 && vOff+8 <= len(tiff) {
				num := bo.Uint32(tiff[vOff : vOff+4])
				den := bo.Uint32(tiff[vOff+4 : vOff+8])
				if den > 0 {
					if name == "ExposureTime" && num < den {
						info.Tags[name] = fmt.Sprintf("%d/%ds", num, den)
					} else {
						info.Tags[name] = fmt.Sprintf("%.2g", float64(num)/float64(den))
					}
				}
			}
		}
	}
	return exifSub
}

// FormatTable renders a human-readable key-value metadata report.
func FormatTable(w io.Writer, info *Info, noColor bool) error {
	keyFmt := func(k string) string {
		if noColor {
			return fmt.Sprintf("%-18s", k+":")
		}
		return fmt.Sprintf("\x1b[38;5;81m%-18s\x1b[0m", k+":")
	}
	fmt.Fprintf(w, "%s %s\n", keyFmt("File"), info.File)
	fmt.Fprintf(w, "%s %s\n", keyFmt("Format"), info.Format)
	fmt.Fprintf(w, "%s %s (%d bytes)\n", keyFmt("Size"), archive.HumanSize(uint64(max(info.FileSize, 0))), info.FileSize)
	if info.ModTime != "" {
		fmt.Fprintf(w, "%s %s\n", keyFmt("Modified"), info.ModTime)
	}
	for _, k := range slices.Sorted(maps.Keys(info.Properties)) {
		fmt.Fprintf(w, "%s %s\n", keyFmt(k), info.Properties[k])
	}
	if len(info.Tags) > 0 {
		if noColor {
			fmt.Fprintln(w, "--- Tags ---")
		} else {
			fmt.Fprintln(w, "\x1b[1;38;5;214m── Tags ──\x1b[0m")
		}
		for _, k := range slices.Sorted(maps.Keys(info.Tags)) {
			fmt.Fprintf(w, "%s %s\n", keyFmt(k), info.Tags[k])
		}
	}
	return nil
}

// FormatLines returns plain lines for the interactive image metadata overlay.
func FormatLines(info *Info) []string {
	var buf bytes.Buffer
	_ = FormatTable(&buf, info, true)
	return strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
}

// FormatJSON renders one or more Info records as indented JSON.
func FormatJSON(w io.Writer, infos []*Info) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if len(infos) == 1 {
		return enc.Encode(infos[0])
	}
	return enc.Encode(infos)
}

func isoMetaInfo(path string, fileSize int64, modTime string, listing *archive.Listing) *Info {
	info := &Info{
		File:     path,
		Format:   "ISO 9660",
		FileSize: fileSize,
		ModTime:  modTime,
		Properties: map[string]string{
			"entries":    strconv.Itoa(listing.TotalEntries),
			"block_size": fmt.Sprintf("%d bytes", listing.BlockSize),
			"data_size":  archive.HumanSize(listing.TotalRaw),
		},
		Tags: make(map[string]string),
	}
	if listing.VolumeID != "" {
		info.Tags["volume_id"] = listing.VolumeID
	}
	if listing.Truncated {
		info.Properties["truncated"] = "true"
	}
	return info
}
