package fsnav

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStress20kDirListAndSiblings(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 20k file stress test in -short mode")
	}
	dir := t.TempDir()
	const count = 20_000
	for i := 0; i < count; i++ {
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("img_%05d.jpg", i)))
		if err != nil {
			t.Fatalf("create file %d: %v", i, err)
		}
		_ = f.Close()
	}

	t0 := time.Now()
	entries, truncated, err := ListDir(dir, false)
	listDur := time.Since(t0)
	if err != nil {
		t.Fatalf("ListDir(20k): %v", err)
	}
	if truncated || len(entries) != count {
		t.Fatalf("expected %d entries (truncated=false), got %d (truncated=%v)", count, len(entries), truncated)
	}
	if entries[0].statLoaded {
		t.Error("expected lazy stat (statLoaded=false) for 20k-entry directory")
	}

	target := filepath.Join(dir, "img_10000.jpg")
	t1 := time.Now()
	next, pos, total, ok := StepSibling(target, +1, false)
	stepDur := time.Since(t1)
	if !ok || total != count || pos != 10002 || filepath.Base(next) != "img_10001.jpg" {
		t.Fatalf("StepSibling(20k) = (%q, %d, %d, %v), want (img_10001.jpg, 10002, 20000, true)", next, pos, total, ok)
	}

	t.Logf("20,000 files: ListDir=%v (lazy stat), StepSibling=%v (zero stat)", listDur, stepDur)
}
