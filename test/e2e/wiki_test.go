package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWikiLint(t *testing.T) {
	bin, err := exec.LookPath("wiki-engine")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("wiki-engine is required in CI: %v", err)
		}
		t.Skip("wiki-engine not installed on PATH; install with: go install github.com/ramayac/go-wiki-engine/cmd/wiki-engine@v1.7.0")
	}

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	cmd := exec.Command(bin, "lint")
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("wiki-engine lint failed: %v\n%s", err, string(out))
	}
}
