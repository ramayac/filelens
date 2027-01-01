package archive

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeTestZip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	_ = zw.SetComment("filelens test archive")

	w1, err := zw.Create("docs/hello.md")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w1.Write([]byte("# Hello from zip\n"))

	w2, err := zw.Create("data.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w2.Write([]byte(`{"ok":true}`))

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestZipInspectAndReadEntry(t *testing.T) {
	raw := makeTestZip(t)
	if !IsZip(raw) {
		t.Fatal("expected IsZip=true")
	}
	listing, err := FromBytes("test.zip", raw)
	if err != nil {
		t.Fatalf("FromBytes: %v", err)
	}
	if len(listing.Entries) != 2 || listing.Comment != "filelens test archive" {
		t.Fatalf("unexpected listing: %+v", listing)
	}

	got, err := listing.ReadEntry("data.json")
	if err != nil || string(got) != `{"ok":true}` {
		t.Errorf("ReadEntry(data.json) = %q, %v", got, err)
	}

	var cat bytes.Buffer
	if err := RenderCat(&cat, listing, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cat.String(), "docs/hello.md") || !strings.Contains(cat.String(), "data.json") {
		t.Errorf("unexpected cat listing:\n%s", cat.String())
	}

	// Open and Close from disk + sortMode.String
	zipPath := filepath.Join(t.TempDir(), "disk.zip")
	if err := os.WriteFile(zipPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	diskListing, err := Open(zipPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if len(diskListing.Entries) != 2 {
		t.Errorf("expected 2 disk entries, got %d", len(diskListing.Entries))
	}
	if err := diskListing.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	for _, sm := range []sortMode{sortPath, sortSize, sortPacked, sortDate} {
		if sm.String() == "" {
			t.Errorf("empty sortMode(%d).String()", sm)
		}
	}
}

func FuzzFromBytes(f *testing.F) {
	f.Add([]byte("PK\x03\x04"))
	f.Add([]byte("not an archive"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if l, err := FromBytes("fuzz.zip", data); err == nil && l != nil {
			_ = l.Close()
		}
		if l, err := FromISOBytes("fuzz.iso", data); err == nil && l != nil {
			_ = l.Close()
		}
	})
}
