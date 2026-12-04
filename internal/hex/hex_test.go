package hex

import (
	"strings"
	"testing"
)

func TestDump(t *testing.T) {
	out := string(Dump([]byte("Hello\x00World!")))
	if !strings.Contains(out, "00000000  48 65 6c 6c 6f 00 57 6f") {
		t.Errorf("unexpected hex bytes: %q", out)
	}
	if !strings.Contains(out, "|Hello.World!|") {
		t.Errorf("unexpected ASCII column: %q", out)
	}
}
