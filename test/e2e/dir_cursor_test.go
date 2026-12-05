package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func (s *ptySession) reset() {
	s.mu.Lock()
	s.buf.Reset()
	s.mu.Unlock()
}

// TestE2EDirCursorKeepsLastViewedFile reproduces the bug where Home from a
// file view reset the directory cursor to the first entry instead of the
// file that was last viewed.
func TestE2EDirCursorKeepsLastViewedFile(t *testing.T) {
	dir := t.TempDir()
	for i := range 60 {
		name := filepath.Join(dir, fmt.Sprintf("f%03d.txt", i))
		if err := os.WriteFile(name, fmt.Appendf(nil, "content-%03d\n", i), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := startPTY(t, "--no-color", dir)
	s.waitFor("f000.txt", 2*time.Second)

	// Move cursor down to f030.txt (3 x PgDn = 30 entries) and open it.
	for range 3 {
		s.send("\x1b[6~")
		time.Sleep(30 * time.Millisecond)
	}
	s.send("\r")
	s.waitFor("content-030", 2*time.Second)

	// Step to sibling f035.txt with Right arrow.
	for range 5 {
		s.send("\x1b[C")
		time.Sleep(50 * time.Millisecond)
	}
	s.waitFor("content-035", 2*time.Second)

	// Home returns to the directory listing.
	s.reset()
	s.send("\x1b[H")
	s.waitFor("DIR:", 2*time.Second)

	// Enter must reopen f035.txt because the cursor stays on it.
	s.reset()
	s.send("\r")
	s.waitFor("content-0", 2*time.Second)
	s.waitFor("content-035", 500*time.Millisecond)

	s.send("q")
	time.Sleep(50 * time.Millisecond)
	s.send("q")
	s.waitExit(2 * time.Second)
}
