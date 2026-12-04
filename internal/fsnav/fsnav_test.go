package fsnav

import (
	"os"
	"path/filepath"
	"testing"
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
