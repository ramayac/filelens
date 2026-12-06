package archive

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// buildSyntheticISO creates a minimal, spec-compliant ISO 9660 image in memory:
//   - Sector 16: Primary Volume Descriptor ("CD001", VolumeID "FILELENS_ISO")
//   - Sector 18: Root directory containing HELLO.TXT;1
//   - Sector 19: File payload for HELLO.TXT
func buildSyntheticISO() []byte {
	const sec = 2048
	img := make([]byte, 20*sec)

	// Sector 16: Primary Volume Descriptor
	pvd := img[16*sec : 17*sec]
	pvd[0] = 0x01
	copy(pvd[1:6], "CD001")
	pvd[6] = 0x01
	copy(pvd[40:72], "FILELENS_ISO                    ")
	binary.LittleEndian.PutUint16(pvd[128:130], sec)

	// Root directory record inside PVD [156:190]
	root := pvd[156:190]
	root[0] = 34
	binary.LittleEndian.PutUint32(root[2:6], 18)    // Root LBA = sector 18
	binary.LittleEndian.PutUint32(root[10:14], sec) // Root size = 1 sector
	root[25] = 0x02                                 // Directory flag
	root[32] = 1
	root[33] = 0x00

	// Sector 18: Root directory contents
	dir := img[18*sec : 19*sec]
	payload := []byte("hello from ISO 9660!\n")
	name := "HELLO.TXT;1"
	recLen := 33 + len(name)
	if recLen%2 != 0 {
		recLen++
	}
	dir[0] = byte(recLen)
	binary.LittleEndian.PutUint32(dir[2:6], 19) // File LBA = sector 19
	binary.LittleEndian.PutUint32(dir[10:14], uint32(len(payload)))
	dir[18] = 126 // 2026
	dir[19] = 12
	dir[20] = 4
	dir[25] = 0x00 // Regular file
	dir[32] = byte(len(name))
	copy(dir[33:], name)

	// Sector 19: File payload
	copy(img[19*sec:], payload)
	return img
}

func TestISOInspectAndReadEntry(t *testing.T) {
	raw := buildSyntheticISO()
	if !IsISOAt(bytes.NewReader(raw)) {
		t.Fatal("expected IsISOAt=true")
	}
	listing, err := FromISOBytes("test.iso", raw)
	if err != nil {
		t.Fatalf("FromISOBytes: %v", err)
	}
	if listing.Kind != "ISO" || listing.VolumeID != "FILELENS_ISO" || len(listing.Entries) != 1 {
		t.Fatalf("unexpected ISO listing: %+v", listing)
	}
	if listing.Entries[0].Name != "HELLO.TXT" {
		t.Errorf("expected cleaned name HELLO.TXT, got %q", listing.Entries[0].Name)
	}
	got, err := listing.ReadEntry("HELLO.TXT")
	if err != nil || string(got) != "hello from ISO 9660!\n" {
		t.Errorf("ReadEntry(HELLO.TXT) = %q, %v", got, err)
	}

	// IsISOFile and OpenISO from disk
	isoPath := filepath.Join(t.TempDir(), "disc.iso")
	if err := os.WriteFile(isoPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if !IsISOFile(isoPath) {
		t.Fatal("expected IsISOFile=true")
	}
	diskISO, err := OpenISO(isoPath)
	if err != nil {
		t.Fatalf("OpenISO: %v", err)
	}
	if len(diskISO.Entries) != 1 || diskISO.VolumeID != "FILELENS_ISO" {
		t.Errorf("unexpected disk ISO: %+v", diskISO)
	}
	_ = diskISO.Close()
}
