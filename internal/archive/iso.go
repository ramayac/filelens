package archive

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

const (
	isoSectorSize = 2048
	isoPVDOffset  = 16 * isoSectorSize // Sector 16: Primary Volume Descriptor
	maxISODepth   = 32
)

type isoFileLoc struct {
	lba  uint32
	size uint32
}

// IsISOAt checks for the ISO 9660 Primary Volume Descriptor signature ("CD001") at sector 16.
func IsISOAt(r io.ReaderAt) bool {
	var sig [6]byte
	if _, err := r.ReadAt(sig[:], isoPVDOffset); err != nil {
		return false
	}
	return sig[0] == 0x01 && string(sig[1:6]) == "CD001"
}

// IsISOFile opens path briefly and checks for ISO 9660 magic at sector 16.
func IsISOFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	return IsISOAt(f)
}

// OpenISO inspects an ISO 9660 image on disk using io.ReaderAt (never loads the full ISO into RAM).
func OpenISO(path string) (*Listing, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	l, err := parseISO(path, f)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	l.closer = f
	return l, nil
}

// FromISOBytes inspects an ISO 9660 image already in memory (used in tests or nested views).
func FromISOBytes(name string, data []byte) (*Listing, error) {
	return parseISO(name, bytes.NewReader(data))
}

func parseISO(name string, r io.ReaderAt) (*Listing, error) {
	var pvd [isoSectorSize]byte
	if _, err := r.ReadAt(pvd[:], isoPVDOffset); err != nil {
		return nil, fmt.Errorf("read ISO PVD: %w", err)
	}
	if pvd[0] != 0x01 || string(pvd[1:6]) != "CD001" {
		return nil, fmt.Errorf("not an ISO 9660 Primary Volume Descriptor")
	}

	volID := strings.TrimSpace(string(pvd[40:72]))
	blockSize := int(binary.LittleEndian.Uint16(pvd[128:130]))
	if blockSize == 0 || blockSize > 65536 {
		blockSize = isoSectorSize
	}

	// Root directory record lives at bytes 156..190 of PVD.
	rootRec := pvd[156:190]
	rootLBA := binary.LittleEndian.Uint32(rootRec[2:6])
	rootSize := binary.LittleEndian.Uint32(rootRec[10:14])

	locs := make(map[string]isoFileLoc)
	visited := make(map[uint32]bool)

	l := &Listing{
		Name:      name,
		Kind:      "ISO",
		VolumeID:  volID,
		BlockSize: blockSize,
		readEntryFn: func(target string) ([]byte, error) {
			loc, ok := locs[target]
			if !ok {
				return nil, fmt.Errorf("ISO entry not found: %s", target)
			}
			readLen := int64(loc.size)
			if readLen > maxEntryReadBytes {
				readLen = maxEntryReadBytes
			}
			buf := make([]byte, readLen)
			off := int64(loc.lba) * int64(blockSize)
			n, err := r.ReadAt(buf, off)
			if err != nil && err != io.EOF {
				return nil, err
			}
			return buf[:n], nil
		},
	}

	walkISODir(r, blockSize, "", rootLBA, rootSize, 0, visited, locs, l)
	l.TotalEntries = len(l.Entries)
	return l, nil
}

func walkISODir(r io.ReaderAt, blockSize int, prefix string, lba, size uint32, depth int, visited map[uint32]bool, locs map[string]isoFileLoc, l *Listing) {
	if depth > maxISODepth || size == 0 || visited[lba] {
		return
	}
	visited[lba] = true

	// Cap directory read to 4 MiB for safety against malformed ISOs.
	if size > 4*1024*1024 {
		size = 4 * 1024 * 1024
	}
	dirBuf := make([]byte, size)
	n, err := r.ReadAt(dirBuf, int64(lba)*int64(blockSize))
	if err != nil && err != io.EOF {
		return
	}
	dirBuf = dirBuf[:n]

	pos := 0
	for pos < len(dirBuf) {
		recLen := int(dirBuf[pos])
		if recLen == 0 {
			// Padding to next logical block boundary
			nextBlock := ((pos / blockSize) + 1) * blockSize
			if nextBlock <= pos {
				break
			}
			pos = nextBlock
			continue
		}
		if pos+recLen > len(dirBuf) || recLen < 34 {
			break
		}
		rec := dirBuf[pos : pos+recLen]
		pos += recLen

		nameLen := int(rec[32])
		if 33+nameLen > len(rec) || nameLen == 0 {
			continue
		}
		rawName := rec[33 : 33+nameLen]
		// Skip "." (0x00) and ".." (0x01) entries
		if nameLen == 1 && (rawName[0] == 0x00 || rawName[0] == 0x01) {
			continue
		}

		entryName := cleanISOName(string(rawName))
		if entryName == "" {
			continue
		}
		fullPath := entryName
		if prefix != "" {
			fullPath = prefix + "/" + entryName
		}

		if len(l.Entries) >= MaxEntries {
			l.Truncated = true
			return
		}

		entryLBA := binary.LittleEndian.Uint32(rec[2:6])
		entrySize := binary.LittleEndian.Uint32(rec[10:14])
		flags := rec[25]
		isDir := (flags & 0x02) != 0
		modTime := parseISODate(rec[18:25])

		mode := os.FileMode(0o444)
		if isDir {
			mode = os.ModeDir | 0o555
			fullPath += "/"
		}

		l.Entries = append(l.Entries, Entry{
			Name:             fullPath,
			IsDir:            isDir,
			CompressedSize:   uint64(entrySize),
			UncompressedSize: uint64(entrySize),
			Modified:         modTime,
			Mode:             mode,
		})
		if !isDir {
			l.TotalRaw += uint64(entrySize)
			l.TotalCompressed += uint64(entrySize)
			locs[fullPath] = isoFileLoc{lba: entryLBA, size: entrySize}
		} else {
			walkISODir(r, blockSize, strings.TrimSuffix(fullPath, "/"), entryLBA, entrySize, depth+1, visited, locs, l)
		}
	}
}

func cleanISOName(s string) string {
	// Strip ISO 9660 ";1" version number suffix
	if idx := strings.IndexByte(s, ';'); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimRight(s, ".")
}

func parseISODate(b []byte) time.Time {
	if len(b) < 7 || b[1] < 1 || b[1] > 12 || b[2] < 1 || b[2] > 31 {
		return time.Time{}
	}
	year := 1900 + int(b[0])
	return time.Date(year, time.Month(b[1]), int(b[2]), int(b[3]), int(b[4]), int(b[5]), 0, time.UTC)
}
