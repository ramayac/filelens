package buffer

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenFileMmapAndLines(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.txt")
	content := "alpha\r\nbeta\ngamma"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	b, err := OpenFile(p)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	defer b.Close()

	if b.LineCount() != 3 {
		t.Fatalf("expected 3 lines, got %d", b.LineCount())
	}
	want := []string{"alpha", "beta", "gamma"}
	for i, w := range want {
		if got := string(b.Line(i)); got != w {
			t.Errorf("line %d: got %q, want %q", i, got, w)
		}
	}
	if b.IsBinary() {
		t.Error("expected non-binary")
	}
	if b.LineEnding() != "Mixed" {
		t.Errorf("expected Mixed line endings, got %q", b.LineEnding())
	}
}

func TestOpenEmptyFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := OpenFile(p)
	if err != nil {
		t.Fatalf("OpenFile empty: %v", err)
	}
	defer b.Close()
	if b.LineCount() != 0 {
		t.Errorf("expected 0 lines, got %d", b.LineCount())
	}
}

func TestTransparentGzip(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "log.txt.gz")
	var gzBuf bytes.Buffer
	zw := gzip.NewWriter(&gzBuf)
	_, _ = zw.Write([]byte("line1\nline2\n"))
	_ = zw.Close()
	if err := os.WriteFile(p, gzBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	b, err := OpenFile(p)
	if err != nil {
		t.Fatalf("OpenFile gz: %v", err)
	}
	defer b.Close()
	if !b.Gzipped() {
		t.Error("expected Gzipped=true")
	}
	if b.LineCount() != 2 || string(b.Line(1)) != "line2" {
		t.Errorf("unexpected lines: count=%d line1=%q", b.LineCount(), string(b.Line(1)))
	}
}

func TestAsyncStream(t *testing.T) {
	pr, pw := io.Pipe()
	b := FromReaderAsync("stdin", pr)

	go func() {
		_, _ = pw.Write([]byte("first\n"))
		time.Sleep(15 * time.Millisecond)
		_, _ = pw.Write([]byte("second\nthird"))
		_ = pw.Close()
	}()

	deadline := time.Now().Add(2 * time.Second)
	for !b.Done() && time.Now().Before(deadline) {
		select {
		case <-b.Updates():
		case <-time.After(10 * time.Millisecond):
		}
	}
	if !b.Done() {
		t.Fatal("async reader did not finish")
	}
	if b.LineCount() != 3 || string(b.Line(0)) != "first" || string(b.Line(2)) != "third" {
		t.Errorf("unexpected async lines: count=%d, [0]=%q, [2]=%q", b.LineCount(), b.Line(0), b.Line(2))
	}
}

func TestReload(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "grow.log")
	_ = os.WriteFile(p, []byte("one\n"), 0o600)

	b, err := OpenFile(p)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.LineCount() != 1 {
		t.Fatalf("expected 1 line, got %d", b.LineCount())
	}

	_ = os.WriteFile(p, []byte("one\ntwo\nthree\n"), 0o600)
	if err := b.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if b.LineCount() != 3 || string(b.Line(2)) != "three" {
		t.Errorf("expected 3 lines after reload, got %d (%q)", b.LineCount(), b.Line(2))
	}
}

func TestDeviceAndDirectorySafety(t *testing.T) {
	// /dev/null should open cleanly as an empty buffer
	if _, err := os.Stat("/dev/null"); err == nil {
		b, err := OpenFile("/dev/null")
		if err != nil {
			t.Fatalf("OpenFile(/dev/null) failed: %v", err)
		}
		defer b.Close()
		if b.LineCount() != 0 {
			t.Errorf("expected 0 lines for /dev/null, got %d", b.LineCount())
		}
	}

	// /dev/zero must be rejected immediately (never hang or OOM)
	if _, err := os.Stat("/dev/zero"); err == nil {
		if _, err := OpenFile("/dev/zero"); err == nil {
			t.Fatal("expected OpenFile(/dev/zero) to be rejected")
		}
	}

	// Directories must be rejected cleanly
	if _, err := OpenFile(t.TempDir()); err == nil {
		t.Fatal("expected OpenFile(dir) to fail")
	}
}

func BenchmarkLineIndex(b *testing.B) {
	data := bytes.Repeat([]byte("func main() { fmt.Println(\"hello filelens\") }\n"), 20000)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		buf := FromBytes("bench.go", data)
		if buf.LineCount() != 20000 {
			b.Fatal("unexpected line count")
		}
	}
}
