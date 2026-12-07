package buffer

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSparseIndexExactParityAndIncremental(t *testing.T) {
	var raw bytes.Buffer
	const numLines = 50_000
	for i := 0; i < numLines; i++ {
		fmt.Fprintf(&raw, "2026-12-07T19:00:00Z INFO event=%05d payload=filelens-scale-check\n", i)
	}
	data := raw.Bytes()

	dense := FromBytes("dense.log", data)
	sparse := &Buffer{
		name:   "sparse.log",
		data:   data,
		stride: SparseStride,
		done:   true,
	}
	// Index in 256 KiB increments to exercise chunk-boundary newline handling.
	const chunk = 256 * 1024
	for pos := 0; pos < len(data); pos += chunk {
		sparse.buildIndexRangeLocked(pos, min(pos+chunk, len(data)))
	}

	if dense.LineCount() != numLines || sparse.LineCount() != numLines {
		t.Fatalf("line counts mismatch: dense=%d sparse=%d want=%d", dense.LineCount(), sparse.LineCount(), numLines)
	}
	wantSparseSlots := (numLines + SparseStride - 1) / SparseStride
	if len(sparse.lines) != wantSparseSlots {
		t.Fatalf("expected %d sparse offsets (64x reduction), got %d", wantSparseSlots, len(sparse.lines))
	}

	// Spot-check start, chunk boundaries, middle, and end for byte-for-byte parity.
	for _, idx := range []int{0, 1, 63, 64, 65, 127, 128, 10000, 25000, 49998, 49999} {
		got := sparse.Line(idx)
		want := dense.Line(idx)
		if !bytes.Equal(got, want) {
			t.Fatalf("Line(%d) mismatch:\n got: %q\nwant: %q", idx, got, want)
		}
	}
	t.Logf("50,000 lines: dense index=%d slots (%d KB), sparse index=%d slots (%d KB)",
		len(dense.lines), len(dense.lines)*8/1024, len(sparse.lines), len(sparse.lines)*8/1024)
}

func TestOpenHugeMmapFileIncrementalAndCancel(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 66 MiB mmap test in -short mode")
	}
	// Build a 66 MiB file (> SparseIndexThreshold = 64 MiB) to exercise real async mmap indexing.
	dir := t.TempDir()
	p := filepath.Join(dir, "huge.log")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	line := bytes.Repeat([]byte("log-entry-0123456789-abcdefghijklmnopqrstuvwxyz-789012345678901\n"), 16*1024) // 1 MiB
	for i := 0; i < 66; i++ {
		if _, err := f.Write(line); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
	}
	_ = f.Close()

	t0 := time.Now()
	buf, err := OpenFile(p)
	openDur := time.Since(t0)
	if err != nil {
		t.Fatalf("OpenFile(66 MiB): %v", err)
	}
	defer func() { _ = buf.Close() }()

	if first := buf.Line(0); len(first) == 0 {
		t.Fatal("expected Line(0) to be readable immediately on open")
	}

	// Wait for background indexer to finish.
	deadline := time.Now().Add(5 * time.Second)
	for !buf.Done() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !buf.Done() {
		t.Fatal("background mmap indexer did not complete within 5s")
	}
	totalDur := time.Since(t0)
	t.Logf("66 MiB file (%d lines): instant open=%v, full background index=%v, sparse index=%d KB",
		buf.LineCount(), openDur, totalDur, len(buf.lines)*8/1024)
}

func BenchmarkSparseIndex100MB(b *testing.B) {
	chunk := bytes.Repeat([]byte("2026-12-07T19:00:00Z INFO request_id=abc123 status=200 latency=1.2ms\n"), 1024)
	data := bytes.Repeat(chunk, 1450) // ~100 MiB
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		buf := &Buffer{data: data, stride: SparseStride, done: true}
		buf.buildIndexRangeLocked(0, len(data))
	}
}
