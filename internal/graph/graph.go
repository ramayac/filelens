package graph

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/meta"
)

// SchemaVersion is the JSON schema version emitted by Build.
const SchemaVersion = 1

const (
	DefaultDepth     = 4
	DefaultPeekBytes = 2048
	DefaultMaxNodes  = 10000
	DefaultMaxBytes  = 16 * 1024 * 1024
)

// Options controls directory graph traversal, metadata enrichment, and peek caps.
type Options struct {
	Depth         int // 0 = unlimited up to MaxNodes
	DepthSet      bool
	PeekLines     int // 0 = disabled
	PeekBytes     int
	IncludeMeta   bool
	IncludeHidden bool
	MaxNodes      int
	MaxBytes      int
	MetaOpts      meta.ExtractOptions
}

// Graph is the top-level JSON document emitted by `fl --graph`.
type Graph struct {
	SchemaVersion int       `json:"schema_version"`
	Root          string    `json:"root"`
	GeneratedAt   time.Time `json:"generated_at"`
	Truncated     bool      `json:"truncated"`
	Stats         Stats     `json:"stats"`
	Node          *Node     `json:"node"`
	Edges         []Edge    `json:"edges,omitempty"`
}

// Stats summarizes the walked directory tree.
type Stats struct {
	Dirs       int   `json:"dirs"`
	Files      int   `json:"files"`
	Symlinks   int   `json:"symlinks"`
	Skipped    int   `json:"skipped"`
	TotalBytes int64 `json:"total_bytes"`
}

// Node represents a directory, file, or symlink in the graph.
type Node struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	Kind              string    `json:"kind"`
	Size              int64     `json:"size,omitempty"`
	Mode              string    `json:"mode,omitempty"`
	ModTime           time.Time `json:"mod_time,omitempty"`
	Format            string    `json:"format,omitempty"`
	Meta              *NodeMeta `json:"meta,omitempty"`
	Peek              string    `json:"peek,omitempty"`
	PeekTruncated     bool      `json:"peek_truncated,omitempty"`
	Target            string    `json:"target,omitempty"`
	Broken            bool      `json:"broken,omitempty"`
	Children          []*Node   `json:"children,omitempty"`
	ChildrenTruncated bool      `json:"children_truncated,omitempty"`
}

// NodeMeta holds optional metadata extracted via internal/meta when -m/--meta is set.
type NodeMeta struct {
	Format     string            `json:"format,omitempty"`
	Properties map[string]string `json:"properties,omitempty"`
	Tags       map[string]string `json:"tags,omitempty"`
}

// Edge represents a directed relationship between nodes (for example, a symlink).
type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}

type devIno struct {
	dev uint64
	ino uint64
}

type builder struct {
	opts           Options
	reg            *lang.Registry
	visited        map[devIno]struct{}
	nodeCount      int
	remainingBytes int
	stats          Stats
	edges          []Edge
	truncated      bool
}

// Build walks root read-only and returns a bounded directory Graph.
func Build(root string, opts Options, reg *lang.Registry) (*Graph, error) {
	if root == "" {
		root = "."
	}
	if !opts.DepthSet && opts.Depth == 0 {
		opts.Depth = DefaultDepth
	}
	if opts.Depth < 0 {
		return nil, fmt.Errorf("invalid depth %d: must be >= 0", opts.Depth)
	}
	if opts.PeekLines < 0 {
		return nil, fmt.Errorf("invalid peek lines %d: must be >= 0", opts.PeekLines)
	}
	if opts.PeekBytes <= 0 {
		opts.PeekBytes = DefaultPeekBytes
	}
	if opts.MaxNodes <= 0 {
		opts.MaxNodes = DefaultMaxNodes
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultMaxBytes
	}

	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(absRoot)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("graph root %q is not a directory", root)
	}

	b := &builder{
		opts:           opts,
		reg:            reg,
		visited:        make(map[devIno]struct{}),
		remainingBytes: opts.MaxBytes,
	}

	if id, ok := fileDevIno(fi); ok {
		b.visited[id] = struct{}{}
	}

	rootNode := &Node{
		ID:      ".",
		Name:    filepath.Base(absRoot),
		Kind:    "dir",
		Mode:    fi.Mode().String(),
		ModTime: fi.ModTime().UTC(),
	}
	b.nodeCount = 1
	b.stats.Dirs = 1

	b.walkDir(absRoot, "", rootNode, 0)

	return &Graph{
		SchemaVersion: SchemaVersion,
		Root:          absRoot,
		GeneratedAt:   time.Now().UTC(),
		Truncated:     b.truncated,
		Stats:         b.stats,
		Node:          rootNode,
		Edges:         b.edges,
	}, nil
}

// WriteJSON encodes g as pretty-printed JSON to w.
func WriteJSON(w io.Writer, g *Graph) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(g)
}

func (b *builder) walkDir(absDir, relDir string, parent *Node, depth int) {
	entries, err := os.ReadDir(absDir)
	if err != nil {
		b.stats.Skipped++
		return
	}

	// Deterministic order: directories first, then files, sorted by lowercase name.
	sort.Slice(entries, func(i, j int) bool {
		di, dj := entries[i].IsDir(), entries[j].IsDir()
		if di != dj {
			return di
		}
		li, lj := strings.ToLower(entries[i].Name()), strings.ToLower(entries[j].Name())
		if li != lj {
			return li < lj
		}
		return entries[i].Name() < entries[j].Name()
	})

	for _, entry := range entries {
		name := entry.Name()
		if !b.opts.IncludeHidden && strings.HasPrefix(name, ".") {
			continue
		}

		childAbs := filepath.Join(absDir, name)
		childRel := name
		if relDir != "" {
			childRel = relDir + "/" + name
		}

		fi, err := entry.Info()
		if err != nil {
			b.stats.Skipped++
			continue
		}
		mode := fi.Mode()

		// Symlinks are recorded as nodes + edges and never followed.
		if mode&os.ModeSymlink != 0 {
			if b.nodeCount >= b.opts.MaxNodes {
				parent.ChildrenTruncated = true
				b.truncated = true
				return
			}
			target, _ := os.Readlink(childAbs)
			_, statErr := os.Stat(childAbs)
			node := &Node{
				ID:      childRel,
				Name:    name,
				Kind:    "symlink",
				Mode:    mode.String(),
				ModTime: fi.ModTime().UTC(),
				Target:  filepath.ToSlash(target),
				Broken:  statErr != nil,
			}
			parent.Children = append(parent.Children, node)
			b.edges = append(b.edges, Edge{
				From: childRel,
				To:   filepath.ToSlash(target),
				Kind: "symlink",
			})
			b.nodeCount++
			b.stats.Symlinks++
			continue
		}

		if mode.IsDir() {
			if b.nodeCount >= b.opts.MaxNodes {
				parent.ChildrenTruncated = true
				b.truncated = true
				return
			}
			node := &Node{
				ID:      childRel,
				Name:    name,
				Kind:    "dir",
				Mode:    mode.String(),
				ModTime: fi.ModTime().UTC(),
			}
			parent.Children = append(parent.Children, node)
			b.nodeCount++
			b.stats.Dirs++

			// Guard against hard-linked/bind-mounted directory cycles via (dev, ino).
			if id, ok := fileDevIno(fi); ok {
				if _, seen := b.visited[id]; seen {
					node.ChildrenTruncated = true
					b.truncated = true
					continue
				}
				b.visited[id] = struct{}{}
			}

			if b.opts.Depth > 0 && depth+1 >= b.opts.Depth {
				if hasVisibleEntries(childAbs, b.opts.IncludeHidden) {
					node.ChildrenTruncated = true
					b.truncated = true
				}
				continue
			}

			b.walkDir(childAbs, childRel, node, depth+1)
			continue
		}

		// Reject unsafe special files (FIFOs, sockets, device nodes).
		if err := buffer.ValidatePathMode(childAbs, fi); err != nil {
			b.stats.Skipped++
			continue
		}

		if b.nodeCount >= b.opts.MaxNodes {
			parent.ChildrenTruncated = true
			b.truncated = true
			return
		}

		node := &Node{
			ID:      childRel,
			Name:    name,
			Kind:    "file",
			Size:    fi.Size(),
			Mode:    mode.String(),
			ModTime: fi.ModTime().UTC(),
		}
		if b.reg != nil {
			if l := b.reg.Detect(name, nil); l != nil && l.Name() != "Plain" {
				node.Format = l.Name()
			}
		}

		if b.opts.IncludeMeta {
			if info, err := meta.ExtractWithOptions(childAbs, nil, b.reg, b.opts.MetaOpts); err == nil && info != nil {
				nm := &NodeMeta{
					Format:     info.Format,
					Properties: info.Properties,
					Tags:       info.Tags,
				}
				if node.Format == "" && info.Format != "" {
					node.Format = info.Format
				}
				node.Meta = nm
			}
		}

		if b.opts.PeekLines > 0 && b.remainingBytes > 0 && fi.Size() > 0 {
			limit := b.opts.PeekBytes
			if limit > b.remainingBytes {
				limit = b.remainingBytes
			}
			if peek, trunc, ok := readUTF8Peek(childAbs, b.opts.PeekLines, limit); ok {
				node.Peek = peek
				node.PeekTruncated = trunc
				b.remainingBytes -= len(peek)
				if b.remainingBytes <= 0 {
					b.remainingBytes = 0
					b.truncated = true
				}
			}
		}

		parent.Children = append(parent.Children, node)
		b.nodeCount++
		b.stats.Files++
		b.stats.TotalBytes += fi.Size()
	}
}

func fileDevIno(fi os.FileInfo) (devIno, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return devIno{}, false
	}
	return devIno{dev: uint64(st.Dev), ino: uint64(st.Ino)}, true
}

func hasVisibleEntries(dir string, includeHidden bool) bool {
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	for {
		names, err := f.Readdirnames(32)
		for _, name := range names {
			if includeHidden || !strings.HasPrefix(name, ".") {
				return true
			}
		}
		if err != nil {
			return false
		}
	}
}

// readUTF8Peek reads up to maxLines lines and maxBytes bytes from a UTF-8 text file.
// Returns ok=false for binary or non-UTF-8 files.
func readUTF8Peek(path string, maxLines, maxBytes int) (peek string, truncated bool, ok bool) {
	if maxLines <= 0 || maxBytes <= 0 {
		return "", false, false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false, false
	}
	defer f.Close()

	// Read one extra byte so we can tell if the file exceeded maxBytes.
	raw, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil || len(raw) == 0 {
		return "", false, false
	}

	probeLen := len(raw)
	if probeLen > 512 {
		probeLen = 512
	}
	probe := raw[:probeLen]
	if bytes.IndexByte(probe, 0) >= 0 {
		return "", false, false
	}
	// Trim up to 3 trailing bytes of a split UTF-8 sequence at the probe boundary.
	validProbe := trimIncompleteUTF8(probe)
	if !utf8.Valid(validProbe) {
		return "", false, false
	}

	hitByteCap := len(raw) > maxBytes
	if hitByteCap {
		raw = trimIncompleteUTF8(raw[:maxBytes])
	}
	if !utf8.Valid(raw) {
		return "", false, false
	}

	// Walk line boundaries up to maxLines.
	lines := 0
	cut := len(raw)
	hitLineCap := false
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\n' {
			lines++
			if lines == maxLines {
				cut = i + 1
				if cut < len(raw) || hitByteCap {
					hitLineCap = true
				}
				break
			}
		}
	}

	return string(raw[:cut]), hitByteCap || hitLineCap, true
}

func trimIncompleteUTF8(b []byte) []byte {
	for i := 0; i < 4 && len(b) > 0; i++ {
		if utf8.Valid(b) {
			return b
		}
		b = b[:len(b)-1]
	}
	return b
}
