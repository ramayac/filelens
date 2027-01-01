package ocr

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFakePicgrep(t *testing.T, dir, body string) string {
	t.Helper()
	p := filepath.Join(dir, "picgrep")
	script := "#!/bin/sh\n" + body + "\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParsePicgrepJSONRegionsAndReadingOrder(t *testing.T) {
	// Out-of-order spans: bottom total first, then top-right badge, then top-left header,
	// plus a low-confidence noise span below minConf (0.5).
	sample := `[
  {
    "path": "/tmp/invoice.png",
    "blake3": "abc",
    "matched_boxes": [],
    "outputs": {
      "ocr/rapid": {
        "ocr_spans": [
          {"text": "Total: $42.00", "box": [0.65, 0.80, 0.92, 0.86], "conf": 0.96},
          {"text": "INV-2048",      "box": [0.70, 0.06, 0.90, 0.11], "conf": 0.94},
          {"text": "Invoice",       "box": [0.08, 0.06, 0.28, 0.11], "conf": 0.98},
          {"text": "ghost_noise",   "box": [0.45, 0.45, 0.55, 0.50], "conf": 0.20}
        ]
      }
    }
  }
]`
	res, err := parsePicgrepJSON([]byte(sample), 0.5)
	if err != nil {
		t.Fatalf("parsePicgrepJSON failed: %v", err)
	}
	if res.Backend != "picgrep" || res.Pack != "ocr/rapid" || len(res.Spans) != 3 {
		t.Fatalf("unexpected parsed metadata/spans: %+v", res)
	}
	// Top row combines "Invoice" (x=0.08) + "INV-2048" (x=0.70) on line 0, followed by "Total: $42.00" on line 1.
	if len(res.Lines) != 2 || res.Lines[0] != "Invoice INV-2048" || res.Lines[1] != "Total: $42.00" {
		t.Fatalf("unexpected reading-order lines: %+v", res.Lines)
	}

	// Verify all 9 frameRegion quadrants
	cases := []struct {
		box  Box
		want string
	}{
		{Box{0.05, 0.05, 0.15, 0.15}, "@top-left"},
		{Box{0.45, 0.05, 0.55, 0.15}, "@top"},
		{Box{0.80, 0.05, 0.90, 0.15}, "@top-right"},
		{Box{0.05, 0.45, 0.15, 0.55}, "@left"},
		{Box{0.45, 0.45, 0.55, 0.55}, "@center"},
		{Box{0.80, 0.45, 0.90, 0.55}, "@right"},
		{Box{0.05, 0.80, 0.15, 0.90}, "@bottom-left"},
		{Box{0.45, 0.80, 0.55, 0.90}, "@bottom"},
		{Box{0.80, 0.80, 0.90, 0.90}, "@bottom-right"},
	}
	for _, tc := range cases {
		if got := frameRegion(tc.box); got != tc.want {
			t.Errorf("frameRegion(%v) = %q, want %q", tc.box, got, tc.want)
		}
	}

	// Fallback to matched_boxes when outputs map is empty
	fallbackJSON := `[{"matched_boxes":[{"label":"text:Error 500","package_id":"ocr/english","box":[0.4,0.05,0.6,0.1],"conf":0.91}],"outputs":{}}]`
	fbRes, err := parsePicgrepJSON([]byte(fallbackJSON), 0.5)
	if err != nil || fbRes.Text != "Error 500" || fbRes.Pack != "ocr/english" {
		t.Fatalf("unexpected fallback parse: %+v err=%v", fbRes, err)
	}

	// Negative: invalid JSON rejected cleanly
	if _, err := parsePicgrepJSON([]byte("{not-json"), 0); err == nil {
		t.Fatal("expected JSON parse error")
	}
}

func TestDrawBoxesAndRenderReport(t *testing.T) {
	base := image.NewRGBA(image.Rect(0, 0, 40, 30))
	spans := []Span{{Text: "Error 500", Box: Box{0.25, 0.20, 0.75, 0.60}, Conf: 0.95, Region: "@top"}}
	annotated := DrawBoxes(base, spans)

	// Top edge pixel at (10, 6) should be painted in emeraldBoxColor, while base remains untouched (0,0,0,0).
	if base.RGBAAt(10, 6) != (color.RGBA{}) {
		t.Fatal("DrawBoxes must not mutate input image")
	}
	if got := annotated.RGBAAt(10, 6); got != emeraldBoxColor {
		t.Errorf("expected emerald border pixel %v at (10,6), got %v", emeraldBoxColor, got)
	}

	rep := string(RenderReport("screen.png", &Result{
		Backend: "picgrep",
		Pack:    "ocr/english",
		Spans:   spans,
		Lines:   []string{"Error 500"},
		Text:    "Error 500",
	}))
	for _, want := range []string{"screen.png", "ocr/english", "Error 500", "95.0%", "@top"} {
		if !strings.Contains(rep, want) {
			t.Errorf("RenderReport missing %q:\n%s", want, rep)
		}
	}
	emptyRep := string(RenderReport("blank.png", &Result{Backend: "picgrep"}))
	if !strings.Contains(emptyRep, "no readable text detected") {
		t.Errorf("expected empty report message, got:\n%s", emptyRep)
	}
}

func TestExtractSubprocessExitCodesAndErrors(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "test.png")
	if err := os.WriteFile(imgPath, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Missing binary fails closed with clear install hint
	missingBin := filepath.Join(dir, "does-not-exist")
	if Available(missingBin) {
		t.Fatal("expected Available() == false when customBin points to missing file")
	}
	if _, err := Extract(imgPath, missingBin, 0); err == nil || !strings.Contains(err.Error(), "OCR requires picgrep") {
		t.Fatalf("expected missing picgrep error, got %v", err)
	}

	// 2. Exit code 0 -> parses JSON spans via Extract and ExtractBytes
	goodBin := writeFakePicgrep(t, dir, `cat <<'EOF'
[{"path":"x","blake3":"h","matched_boxes":[],"outputs":{"ocr/english":{"ocr_spans":[{"text":"OK 200","box":[0.1,0.1,0.3,0.2],"conf":0.99}]}}}]
EOF`)
	if !Available(goodBin) {
		t.Fatal("expected Available() == true with valid mock picgrep")
	}
	res, err := ExtractBytes("mem.png", []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, goodBin, 0.5)
	if err != nil || res.Text != "OK 200" {
		t.Fatalf("ExtractBytes failed: res=%+v err=%v", res, err)
	}

	// 3. Exit code 1 (no matches in picgrep) -> returns empty Result with nil error
	noMatchBin := writeFakePicgrep(t, dir, `echo "[]"; exit 1`)
	emptyRes, err := Extract(imgPath, noMatchBin, 0)
	if err != nil || len(emptyRes.Spans) != 0 {
		t.Fatalf("expected empty Result on exit 1, got res=%+v err=%v", emptyRes, err)
	}

	// 4. Exit code 2 (missing OCR pack E102) -> surfaces stderr diagnostic cleanly
	errBin := writeFakePicgrep(t, dir, `echo "E102: text: used with no OCR pack installed" >&2; exit 2`)
	if _, err := Extract(imgPath, errBin, 0); err == nil || !strings.Contains(err.Error(), "E102") {
		t.Fatalf("expected E102 stderr diagnostic on exit 2, got %v", err)
	}

	// 5. Large stderr (>128 KiB) written before stdout must not deadlock OS pipes
	noisyStderrBin := writeFakePicgrep(t, dir, `head -c 200000 /dev/zero | tr '\0' 'W' >&2
cat <<'EOF'
[{"path":"x","blake3":"h","matched_boxes":[],"outputs":{"ocr/english":{"ocr_spans":[{"text":"NoDeadlock","box":[0.1,0.1,0.3,0.2],"conf":0.95}]}}}]
EOF`)
	noisyRes, err := Extract(imgPath, noisyStderrBin, 0.5)
	if err != nil || noisyRes.Text != "NoDeadlock" {
		t.Fatalf("expected concurrent pipe drain without deadlock, got res=%+v err=%v", noisyRes, err)
	}

	// 6. Oversized stdout (>8 MiB) must immediately return the 8 MiB safety limit error
	hugeStdoutBin := writeFakePicgrep(t, dir, `head -c 9000000 /dev/zero | tr '\0' 'a'`)
	if _, err := Extract(imgPath, hugeStdoutBin, 0); err == nil || !strings.Contains(err.Error(), "exceeds 8 MiB safety limit") {
		t.Fatalf("expected 8 MiB safety limit error, got %v", err)
	}
}

func FuzzParsePicgrepJSON(f *testing.F) {
	f.Add([]byte(`[{"outputs":{"ocr/rapid":{"ocr_spans":[{"text":"Hi","box":[0.1,0.2,0.3,0.4],"conf":0.9}]}}}]`))
	f.Add([]byte(`[{"matched_boxes":[{"label":"text:Err","box":[-1,2,0.5,0.5],"conf":0.8}]}]`))
	f.Add([]byte(`[]`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if res, err := parsePicgrepJSON(data, 0.25); err == nil && res != nil {
			_ = RenderReport("fuzz.png", res)
		}
	})
}
