package fsnav

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ramayac/filelens/internal/term"
)

func TestListDirAndStepSibling(t *testing.T) {
	dir := t.TempDir()
	_ = os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "a.go"), []byte("a"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "b.md"), []byte("b"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, ".hidden"), []byte("h"), 0o600)

	// Hidden files excluded by default; dirs sorted first
	entries, trunc, err := ListDir(dir, false)
	if err != nil || trunc {
		t.Fatalf("ListDir: err=%v trunc=%v", err, trunc)
	}
	if len(entries) != 3 || !entries[0].IsDir || entries[0].Name != "sub" {
		t.Fatalf("unexpected entries: %+v", entries)
	}

	// StepSibling skips dirs and wraps around
	aPath := filepath.Join(dir, "a.go")
	bPath := filepath.Join(dir, "b.md")
	next, pos, total, ok := StepSibling(aPath, +1, false)
	if !ok || next != bPath || pos != 2 || total != 2 {
		t.Errorf("StepSibling(+1): got (%q, %d/%d, %v)", next, pos, total, ok)
	}
	wrap, pos, total, ok := StepSibling(bPath, +1, false)
	if !ok || wrap != aPath || pos != 1 || total != 2 {
		t.Errorf("StepSibling wrap: got (%q, %d/%d, %v)", wrap, pos, total, ok)
	}
	if badge := SiblingBadge(aPath, false); badge != "[1/2]" {
		t.Errorf("SiblingBadge: got %q, want [1/2]", badge)
	}
}

func TestClampScrolloff(t *testing.T) {
	// Total fits in viewport -> top always 0
	if got := term.ClampScrolloff(5, 3, 10, 20, 4); got != 0 {
		t.Errorf("fit viewport: got %d, want 0", got)
	}
	// Moving down near bottom edge pushes viewport forward with 4-line margin
	if got := term.ClampScrolloff(17, 0, 100, 20, 4); got != 2 {
		t.Errorf("scrolloff down: got %d, want 2", got)
	}
	// Moving up near top edge pulls viewport up with 4-line margin
	if got := term.ClampScrolloff(12, 10, 100, 20, 4); got != 8 {
		t.Errorf("scrolloff up: got %d, want 8", got)
	}
}

func TestNearestExistingDir5LevelsDeep(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c", "d", "e", "f")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	// Existing directory returns itself with walked=false.
	got, walked, err := NearestExistingDir(deep)
	if err != nil || walked || got != deep {
		t.Fatalf("existing dir: got=(%q, walked=%v, err=%v), want (%q, false, nil)", got, walked, err, deep)
	}

	// Delete ancestor 5 levels up ("a/b") while pointing at "a/b/c/d/e/f".
	if err := os.RemoveAll(filepath.Join(root, "a", "b")); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	wantAncestor := filepath.Join(root, "a")
	got, walked, err = NearestExistingDir(deep)
	if err != nil || !walked || got != wantAncestor {
		t.Fatalf("5-level deleted ancestor: got=(%q, walked=%v, err=%v), want (%q, true, nil)", got, walked, err, wantAncestor)
	}
}

func TestFormatModePOSIXFixedWidth(t *testing.T) {
	cases := []struct {
		mode os.FileMode
		want string
	}{
		{os.ModeDir | 0o755, "drwxr-xr-x"},
		{os.ModeDir | os.ModeSticky | 0o775, "drwxrwxr-t"},
		{os.ModeDir | os.ModeSticky | 0o777, "drwxrwxrwt"},
		{os.ModeDir | os.ModeSticky | 0o770, "drwxrwx--T"},
		{os.ModeSetuid | os.ModeSetgid | os.ModeSticky | 0o755, "-rwsr-sr-t"},
		{os.ModeSetuid | 0o644, "-rwSr--r--"},
		{os.ModeSymlink | 0o777, "lrwxrwxrwx"},
	}
	for _, tc := range cases {
		got := formatModePOSIX(tc.mode)
		if len(got) != 10 {
			t.Errorf("formatModePOSIX(%v) = %q (len %d), want fixed len 10", tc.mode, got, len(got))
		}
		if got != tc.want {
			t.Errorf("formatModePOSIX(%v) = %q, want %q", tc.mode, got, tc.want)
		}
	}

	// Verify RenderCat outputs aligned directory table and .heic shares media colorization.
	dir := t.TempDir()
	_ = os.Mkdir(filepath.Join(dir, "docs"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "photo.heic"), []byte("heic"), 0o600)
	entries, trunc, err := ListDir(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	var catOut bytes.Buffer
	if err := RenderCat(&catOut, dir, entries, trunc, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(catOut.String(), "docs/") || !strings.Contains(catOut.String(), "photo.heic") {
		t.Errorf("unexpected RenderCat output:\n%s", catOut.String())
	}
	if entryNameColor(Entry{Name: "photo.heic"}) == "" {
		t.Error("expected .heic to receive image color via term.ClassifyFile")
	}
}
