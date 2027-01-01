package graph

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ramayac/filelens/internal/lang/all"
)

func TestBuildTreeSortingSymlinksAndMetaPeek(t *testing.T) {
	dir := t.TempDir()
	// Hidden file and dir
	if err := os.WriteFile(filepath.Join(dir, ".hidden"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Nested directories and files
	if err := os.MkdirAll(filepath.Join(dir, "zeta"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "Alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Title\nLine 2\nLine 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Alpha", "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{0x00, 0x01, 0x02, 0xff}, 0o600); err != nil {
		t.Fatal(err)
	}
	// Symlink loop back to root + broken symlink
	if err := os.Symlink(dir, filepath.Join(dir, "loop")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("does-not-exist", filepath.Join(dir, "broken")); err != nil {
		t.Fatal(err)
	}

	reg := all.DefaultRegistry()
	g, err := Build(dir, Options{
		Depth:       4,
		DepthSet:    true,
		PeekLines:   2,
		PeekBytes:   512,
		IncludeMeta: true,
	}, reg)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if g.SchemaVersion != SchemaVersion || g.Truncated {
		t.Fatalf("unexpected graph header: schema=%d truncated=%v", g.SchemaVersion, g.Truncated)
	}
	if g.Stats.Dirs != 3 || g.Stats.Files != 3 || g.Stats.Symlinks != 2 {
		t.Fatalf("unexpected stats: %+v", g.Stats)
	}

	// Deterministic sort: directories first (Alpha, zeta), then files/symlinks by lowercase name
	var names []string
	byID := make(map[string]*Node)
	for _, c := range g.Node.Children {
		names = append(names, c.Name)
		byID[c.ID] = c
	}
	wantOrder := []string{"Alpha", "zeta", "bin.dat", "broken", "loop", "README.md"}
	if strings.Join(names, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("expected order %v, got %v", wantOrder, names)
	}

	// Check README.md format, meta, and 2-line peek
	readme := byID["README.md"]
	if readme.Format != "Markdown" || readme.Meta == nil || readme.Peek != "# Title\nLine 2\n" || !readme.PeekTruncated {
		t.Fatalf("unexpected README node: %+v", readme)
	}
	// Binary file must skip peek
	if byID["bin.dat"].Peek != "" {
		t.Fatalf("expected binary file to skip peek, got %q", byID["bin.dat"].Peek)
	}
	// Symlinks must record broken status and edges without looping
	if !byID["broken"].Broken || byID["loop"].Broken {
		t.Fatalf("unexpected symlink broken flags: broken=%v loop=%v", byID["broken"].Broken, byID["loop"].Broken)
	}
	if len(g.Edges) != 2 {
		t.Fatalf("expected 2 symlink edges, got %+v", g.Edges)
	}

	// Verify WriteJSON produces valid JSON
	var buf bytes.Buffer
	if err := WriteJSON(&buf, g); err != nil {
		t.Fatalf("WriteJSON failed: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}
}

func TestBuildDepthNodeAndByteCaps(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "a", "b", "c"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a", "b", "c", "leaf.txt"), []byte("leaf\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(strings.Repeat("hello world\n", 100)), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Depth cap = 1 stops descending into "a"
	gDepth, err := Build(dir, Options{Depth: 1, DepthSet: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !gDepth.Truncated || len(gDepth.Node.Children) == 0 || !gDepth.Node.Children[0].ChildrenTruncated {
		t.Fatalf("expected depth=1 truncation on dir a, got %+v", gDepth)
	}

	// 2. MaxNodes cap = 2 stops after root + 1 child
	gNodes, err := Build(dir, Options{Depth: 4, DepthSet: true, MaxNodes: 2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !gNodes.Truncated || !gNodes.Node.ChildrenTruncated || len(gNodes.Node.Children) != 1 {
		t.Fatalf("expected max-nodes=2 truncation, got %+v", gNodes)
	}

	// 3. MaxBytes cap truncates peek
	gBytes, err := Build(dir, Options{Depth: 4, DepthSet: true, PeekLines: 50, PeekBytes: 20, MaxBytes: 15}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !gBytes.Truncated {
		t.Fatalf("expected max-bytes truncation, got %+v", gBytes)
	}
}

func TestBuildIncludeHiddenAndInvalidRoot(t *testing.T) {
	dir := t.TempDir()
	hidden := filepath.Join(dir, ".env")
	if err := os.WriteFile(hidden, []byte("K=V\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	g, err := Build(dir, Options{IncludeHidden: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if g.Stats.Files != 1 || g.Node.Children[0].Name != ".env" {
		t.Fatalf("expected hidden .env included, got %+v", g.Node.Children)
	}

	if _, err := Build(hidden, Options{}, nil); err == nil {
		t.Fatal("expected error when root is a regular file")
	}
}

func TestBuildStress10kFiles(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 10k-file stress test in short mode")
	}
	dir := t.TempDir()
	// Create 100 subdirectories x 100 empty files = 10,000 files
	for d := 0; d < 100; d++ {
		sub := filepath.Join(dir, fmt.Sprintf("d%03d", d))
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		for f := 0; f < 100; f++ {
			p := filepath.Join(sub, fmt.Sprintf("f%03d.txt", f))
			if err := os.WriteFile(p, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	g, err := Build(dir, Options{Depth: 0, DepthSet: true, MaxNodes: 10500}, nil)
	if err != nil {
		t.Fatalf("10k stress Build failed: %v", err)
	}
	if g.Truncated || g.Stats.Files != 10000 || g.Stats.Dirs != 101 {
		t.Fatalf("unexpected 10k stress stats: truncated=%v stats=%+v", g.Truncated, g.Stats)
	}
}
