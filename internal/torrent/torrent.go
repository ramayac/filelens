package torrent

import (
	"bytes"
	"crypto/sha1" // #nosec G505 -- BitTorrent BEP-3 InfoHash mandates SHA-1
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ramayac/filelens/internal/archive"
)

const (
	maxBencodeDepth = 64
	maxTorrentFiles = 100_000
)

// FileEntry describes a file inside a torrent's info dictionary.
type FileEntry struct {
	Path string
	Size int64
}

// Info holds parsed BitTorrent metadata.
type Info struct {
	Name         string
	InfoHash     string // lowercase hex SHA-1 of raw bencoded "info" dict
	Announce     string
	AnnounceList []string
	Comment      string
	CreatedBy    string
	CreationDate time.Time
	PieceLength  int64
	PieceCount   int
	Private      bool
	TotalSize    int64
	Files        []FileEntry
	Truncated    bool
}

// Sniff checks whether path/data looks like a BitTorrent (.torrent) bencode dictionary.
func Sniff(filename string, head []byte) bool {
	if strings.ToLower(filepath.Ext(filename)) == ".torrent" && len(head) > 2 && head[0] == 'd' {
		return true
	}
	return len(head) > 12 && head[0] == 'd' &&
		(bytes.Contains(head, []byte("8:announce")) || bytes.Contains(head, []byte("4:infod")))
}

// Parse decodes a BitTorrent .torrent file from raw bencode bytes.
func Parse(data []byte) (*Info, error) {
	p := &parser{data: data}
	val, err := p.parseValue(0)
	if err != nil {
		return nil, err
	}
	root, ok := val.(map[string]any)
	if !ok {
		return nil, errors.New("torrent root is not a bencode dictionary")
	}

	out := &Info{
		Announce:  asString(root["announce"]),
		Comment:   asString(root["comment"]),
		CreatedBy: asString(root["created by"]),
	}
	if ts, ok := root["creation date"].(int64); ok && ts > 0 {
		out.CreationDate = time.Unix(ts, 0).UTC()
	}

	// announce-list is a list of tiers (each tier is a list of tracker URLs)
	if tiers, ok := root["announce-list"].([]any); ok {
		seen := make(map[string]bool)
		for _, tier := range tiers {
			if urls, ok := tier.([]any); ok {
				for _, u := range urls {
					if s := asString(u); s != "" && !seen[s] {
						seen[s] = true
						out.AnnounceList = append(out.AnnounceList, s)
					}
				}
			}
		}
	}

	if p.infoStart >= 0 && p.infoEnd > p.infoStart && p.infoEnd <= len(data) {
		sum := sha1.Sum(data[p.infoStart:p.infoEnd]) // #nosec G401 -- BitTorrent BEP-3 InfoHash mandates SHA-1
		out.InfoHash = hex.EncodeToString(sum[:])
	}

	if infoDict, ok := root["info"].(map[string]any); ok {
		out.Name = asString(infoDict["name"])
		if pl, ok := infoDict["piece length"].(int64); ok {
			out.PieceLength = pl
		}
		if pieces, ok := infoDict["pieces"].([]byte); ok {
			out.PieceCount = len(pieces) / 20
		}
		if priv, ok := infoDict["private"].(int64); ok && priv == 1 {
			out.Private = true
		}

		// Multi-file vs single-file torrent
		if files, ok := infoDict["files"].([]any); ok {
			for i, rawF := range files {
				if i >= maxTorrentFiles {
					out.Truncated = true
					break
				}
				fd, ok := rawF.(map[string]any)
				if !ok {
					continue
				}
				sz, _ := fd["length"].(int64)
				var parts []string
				if pl, ok := fd["path"].([]any); ok {
					for _, seg := range pl {
						if s := asString(seg); s != "" {
							parts = append(parts, s)
						}
					}
				}
				out.Files = append(out.Files, FileEntry{
					Path: strings.Join(parts, "/"),
					Size: sz,
				})
				out.TotalSize += sz
			}
		} else if sz, ok := infoDict["length"].(int64); ok {
			out.TotalSize = sz
			out.Files = []FileEntry{{Path: out.Name, Size: sz}}
		}
	}

	return out, nil
}

// RenderSummary formats parsed torrent metadata and file listing as readable text for the pager/cat mode.
func RenderSummary(info *Info) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "Name:          %s\n", info.Name)
	if info.InfoHash != "" {
		fmt.Fprintf(&b, "InfoHash:      %s\n", info.InfoHash)
	}
	fmt.Fprintf(&b, "Total Size:    %s (%d bytes)\n", archive.HumanSize(uint64(max(info.TotalSize, 0))), info.TotalSize)
	if info.PieceLength > 0 {
		fmt.Fprintf(&b, "Pieces:        %d x %s\n", info.PieceCount, archive.HumanSize(uint64(info.PieceLength)))
	}
	if info.Private {
		b.WriteString("Private:       yes\n")
	}
	if info.Announce != "" {
		fmt.Fprintf(&b, "Announce:      %s\n", info.Announce)
	}
	if !info.CreationDate.IsZero() {
		fmt.Fprintf(&b, "Created:       %s\n", info.CreationDate.Format(time.RFC3339))
	}
	if info.CreatedBy != "" {
		fmt.Fprintf(&b, "Created By:    %s\n", info.CreatedBy)
	}
	if info.Comment != "" {
		fmt.Fprintf(&b, "Comment:       %s\n", info.Comment)
	}
	if len(info.AnnounceList) > 1 {
		b.WriteString("\n── Trackers ─────────────────────────────────────────\n")
		for _, tr := range info.AnnounceList {
			fmt.Fprintf(&b, "  %s\n", tr)
		}
	}
	b.WriteString("\n── Files ────────────────────────────────────────────\n")
	for _, f := range info.Files {
		fmt.Fprintf(&b, "  %10s  %s\n", archive.HumanSize(uint64(max(f.Size, 0))), f.Path)
	}
	if info.Truncated {
		fmt.Fprintf(&b, "  ... truncated at %d files ...\n", maxTorrentFiles)
	}
	return b.Bytes()
}

type parser struct {
	data      []byte
	pos       int
	infoStart int
	infoEnd   int
}

func (p *parser) parseValue(depth int) (any, error) {
	if depth > maxBencodeDepth {
		return nil, errors.New("bencode nesting too deep")
	}
	if p.pos >= len(p.data) {
		return nil, errors.New("unexpected EOF in bencode")
	}
	switch p.data[p.pos] {
	case 'i':
		return p.parseInt()
	case 'l':
		return p.parseList(depth)
	case 'd':
		return p.parseDict(depth)
	default:
		if p.data[p.pos] >= '0' && p.data[p.pos] <= '9' {
			return p.parseBytes()
		}
		return nil, fmt.Errorf("invalid bencode token %q at %d", p.data[p.pos], p.pos)
	}
}

func (p *parser) parseInt() (int64, error) {
	p.pos++ // skip 'i'
	end := bytes.IndexByte(p.data[p.pos:], 'e')
	if end < 0 {
		return 0, errors.New("unterminated bencode int")
	}
	n, err := strconv.ParseInt(string(p.data[p.pos:p.pos+end]), 10, 64)
	if err != nil {
		return 0, err
	}
	p.pos += end + 1
	return n, nil
}

func (p *parser) parseBytes() ([]byte, error) {
	colon := bytes.IndexByte(p.data[p.pos:], ':')
	if colon < 0 {
		return nil, errors.New("missing ':' in bencode string")
	}
	length, err := strconv.Atoi(string(p.data[p.pos : p.pos+colon]))
	if err != nil || length < 0 {
		return nil, errors.New("invalid bencode string length")
	}
	p.pos += colon + 1
	if p.pos+length > len(p.data) {
		return nil, errors.New("truncated bencode string")
	}
	b := p.data[p.pos : p.pos+length]
	p.pos += length
	return b, nil
}

func (p *parser) parseList(depth int) ([]any, error) {
	p.pos++ // skip 'l'
	var out []any
	for p.pos < len(p.data) && p.data[p.pos] != 'e' {
		v, err := p.parseValue(depth + 1)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if p.pos >= len(p.data) {
		return nil, errors.New("unterminated bencode list")
	}
	p.pos++ // skip 'e'
	return out, nil
}

func (p *parser) parseDict(depth int) (map[string]any, error) {
	p.pos++ // skip 'd'
	out := make(map[string]any)
	for p.pos < len(p.data) && p.data[p.pos] != 'e' {
		keyBytes, err := p.parseBytes()
		if err != nil {
			return nil, err
		}
		key := string(keyBytes)
		valStart := p.pos
		v, err := p.parseValue(depth + 1)
		if err != nil {
			return nil, err
		}
		if depth == 0 && key == "info" {
			p.infoStart = valStart
			p.infoEnd = p.pos
		}
		out[key] = v
	}
	if p.pos >= len(p.data) {
		return nil, errors.New("unterminated bencode dict")
	}
	p.pos++ // skip 'e'
	return out, nil
}

func asString(v any) string {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return ""
}
