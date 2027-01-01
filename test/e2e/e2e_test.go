package e2e

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
)

var (
	buildOnce sync.Once
	binPath   string
	buildErr  error
)

func buildBinary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		tmp, err := os.MkdirTemp("", "filelens-e2e-*")
		if err != nil {
			buildErr = err
			return
		}
		binPath = filepath.Join(tmp, "filelens")
		cmd := exec.Command("go", "build", "-o", binPath, "../../cmd/filelens")
		out, err := cmd.CombinedOutput()
		if err != nil {
			buildErr = &exec.Error{Name: string(out), Err: err}
		}
	})
	if buildErr != nil {
		t.Fatalf("failed to build filelens binary: %v", buildErr)
	}
	return binPath
}

type ptySession struct {
	t   *testing.T
	cmd *exec.Cmd
	f   *os.File
	mu  sync.Mutex
	buf bytes.Buffer
}

func startPTY(t *testing.T, args ...string) *ptySession {
	t.Helper()
	return startPTYWithEnv(t, []string{"XDG_CONFIG_HOME=" + t.TempDir()}, args...)
}

func startPTYWithEnv(t *testing.T, extraEnv []string, args ...string) *ptySession {
	t.Helper()
	bin := buildBinary(t)
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	cmd.Env = append(cmd.Env, extraEnv...)
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		t.Fatalf("pty.StartWithSize: %v", err)
	}
	s := &ptySession{t: t, cmd: cmd, f: ptmx}
	go func() {
		tmp := make([]byte, 4096)
		for {
			n, err := ptmx.Read(tmp)
			if n > 0 {
				s.mu.Lock()
				s.buf.Write(tmp[:n])
				s.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	return s
}

func (s *ptySession) waitFor(substr string, timeout time.Duration) {
	s.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		ok := strings.Contains(s.buf.String(), substr)
		s.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	s.mu.Lock()
	got := s.buf.String()
	s.mu.Unlock()
	s.t.Fatalf("timed out waiting for %q in PTY output (len=%d):\n%q", substr, len(got), got)
}

func (s *ptySession) send(keys string) {
	s.t.Helper()
	if _, err := s.f.Write([]byte(keys)); err != nil {
		s.t.Fatalf("pty write %q: %v", keys, err)
	}
}

func (s *ptySession) waitExit(timeout time.Duration) {
	s.t.Helper()
	done := make(chan error, 1)
	go func() { done <- s.cmd.Wait() }()
	select {
	case err := <-done:
		_ = s.f.Close()
		if err != nil {
			s.t.Fatalf("process exited with error: %v", err)
		}
	case <-time.After(timeout):
		_ = s.cmd.Process.Kill()
		_ = s.f.Close()
		s.t.Fatalf("process did not exit within %v", timeout)
	}
}

func TestE2ECorePagerOpenScrollSearchQuit(t *testing.T) {
	dir := t.TempDir()
	goFile := filepath.Join(dir, "sample.go")
	var src strings.Builder
	src.WriteString("package main\n\n")
	for i := 1; i <= 40; i++ {
		src.WriteString("func helper() {}\n")
	}
	src.WriteString("func targetMarker() {}\n")
	_ = os.WriteFile(goFile, []byte(src.String()), 0o600)

	s := startPTY(t, "--no-color", goFile)
	s.waitFor("package main", 2*time.Second)

	// Search for targetMarker
	s.send("/targetMarker\r")
	s.waitFor("targetMarker", 2*time.Second)

	// Jump back to top, toggle line numbers, then quit
	s.send("glq")
	s.waitExit(2 * time.Second)
}

func TestE2EMarkdownLinkNavigation(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile %s: %v", p, err)
		}
	}

	aPath := filepath.Join(dir, "index.md")
	bPath := filepath.Join(dir, "guide.md")
	mkPath := filepath.Join(dir, "Makefile")
	dotDirReadme := filepath.Join(dir, "docs.v1", "README.md")
	evilSym := filepath.Join(dir, "evil.md")

	mustWrite(aPath, "# Index\n\n[Guide](guide.md#deep-dive) [Web](https://example.com) [Make](Makefile) [Sym](evil.md) [DotDir](docs.v1) [Missing](missing.md)\n")
	mustWrite(bPath, "# Guide\n\n## Deep Dive\nTARGET_CONTENT_HERE\n")
	mustWrite(mkPath, "all:\n")
	mustWrite(dotDirReadme, "# Docs V1\nDOT_DIR_README_OK\n")
	if err := os.Symlink(mkPath, evilSym); err != nil {
		t.Fatalf("Symlink evil.md: %v", err)
	}

	wantOSC52 := func(text string) string {
		return "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x07"
	}

	s := startPTY(t, "--no-color", aPath)
	s.waitFor("# Index", 2*time.Second)

	// 1. Tab focuses the first markdown link, Enter follows it
	s.send("\t")
	s.waitFor("link [1/6]: guide.md#deep-dive", 2*time.Second)
	s.send("\r")
	s.waitFor("TARGET_CONTENT_HERE", 2*time.Second)

	// Ctrl-O goes back to index.md
	s.send("\x0f")
	s.waitFor("index.md", 2*time.Second)

	// 2. Tab twice to focus external URL, Enter copies exact OSC 52 payload without leaving index.md
	s.send("\t\t")
	s.waitFor("url [2/6]: https://example.com", 2*time.Second)
	s.send("\r")
	s.waitFor("copied URL: https://example.com", 2*time.Second)
	s.waitFor(wantOSC52("https://example.com"), 2*time.Second)

	// 3. Tab to extensionless non-md local link (Makefile), Enter copies via OSC 52 instead of opening
	s.send("\t")
	s.waitFor("link [3/6]: Makefile", 2*time.Second)
	s.send("\r")
	s.waitFor("copied non-md link: Makefile", 2*time.Second)
	s.waitFor(wantOSC52("Makefile"), 2*time.Second)

	// 4. Symlink evil.md -> Makefile is rejected with an explicit symlink error
	s.send("\t\t\t\t")
	s.waitFor("link [4/6]: evil.md", 2*time.Second)
	s.send("\r")
	s.waitFor("link blocked (non-md symlink): evil.md", 2*time.Second)

	// 5. Directory with dot in name (docs.v1) opens docs.v1/README.md
	s.send("\t\t\t\t\t")
	s.waitFor("link [5/6]: docs.v1", 2*time.Second)
	s.send("\r")
	s.waitFor("DOT_DIR_README_OK", 2*time.Second)
	s.send("\x0f")
	s.waitFor("index.md", 2*time.Second)

	// 6. Missing .md link reports link not found
	s.send("\t\t\t\t\t\t")
	s.waitFor("link [6/6]: missing.md", 2*time.Second)
	s.send("\r")
	s.waitFor("link not found: missing.md", 2*time.Second)

	s.send("q")
	s.waitExit(2 * time.Second)
}

func TestE2EZipInspectionDrillDown(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "bundle.zip")
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	w, _ := zw.Create("config.json")
	_, _ = w.Write([]byte(`{"service":"filelens-zip-ok"}`))
	_ = zw.Close()
	_ = os.WriteFile(zipPath, zb.Bytes(), 0o600)

	s := startPTY(t, "--no-color", zipPath)
	s.waitFor("config.json", 2*time.Second)

	// Enter drills into config.json in-memory
	s.send("\r")
	s.waitFor("filelens-zip-ok", 2*time.Second)

	// q returns to zip list, second q exits
	s.send("q")
	time.Sleep(50 * time.Millisecond)
	s.send("q")
	s.waitExit(2 * time.Second)
}

func TestE2ELiveReloadFollow(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "app.log")
	_ = os.WriteFile(logPath, []byte("line-one\n"), 0o600)

	s := startPTY(t, "--no-color", logPath)
	s.waitFor("line-one", 2*time.Second)

	// Park at bottom (G) to enable FOLLOW mode
	s.send("G")
	s.waitFor("[FOLLOW]", 2*time.Second)

	// Append a new line to disk and verify live reload renders it
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("LIVE_RELOAD_ARRIVED\n")
	_ = f.Close()

	s.waitFor("LIVE_RELOAD_ARRIVED", 3*time.Second)
	s.send("q")
	s.waitExit(2 * time.Second)
}

func TestE2EBrowseModeSiblingAndParentDir(t *testing.T) {
	dir := t.TempDir()
	aPath := filepath.Join(dir, "01_first.txt")
	bPath := filepath.Join(dir, "02_second.txt")
	_ = os.WriteFile(aPath, []byte("FIRST_FILE_BODY\n"), 0o600)
	_ = os.WriteFile(bPath, []byte("SECOND_FILE_BODY\n"), 0o600)

	s := startPTY(t, "--no-color", "-b", aPath)
	s.waitFor("FIRST_FILE_BODY", 2*time.Second)

	// Right arrow steps to next sibling file
	s.send("\x1b[C")
	s.waitFor("SECOND_FILE_BODY", 2*time.Second)

	// 'u' opens parent directory browser
	s.send("u")
	s.waitFor("DIR:", 2*time.Second)
	s.waitFor("01_first.txt", 2*time.Second)

	s.send("q")
	s.waitExit(2 * time.Second)
}

func TestE2EDirOpenJSONAndHomeBackToDir(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "config.json")
	_ = os.WriteFile(jsonPath, []byte(`{"status":"home-nav-ok"}`+"\n"), 0o600)

	// Open directory directly (like `fl .`)
	s := startPTY(t, "--no-color", dir)
	s.waitFor("DIR:", 2*time.Second)
	s.waitFor("config.json", 2*time.Second)

	// Press Enter to open config.json
	s.send("\r")
	s.waitFor("home-nav-ok", 2*time.Second)

	// Press Home (\x1b[H) to return to the directory view
	s.send("\x1b[H")
	s.waitFor("DIR:", 2*time.Second)
	s.waitFor("config.json", 2*time.Second)

	s.send("q")
	s.waitExit(2 * time.Second)
}

func TestE2EDirOpenImageBrowseLeftRightAndHomeBackToDir(t *testing.T) {
	dir := t.TempDir()
	jpgPath := filepath.Join(dir, "01_photo.jpg")
	txtPath := filepath.Join(dir, "02_notes.txt")

	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(jpgPath, jb.Bytes(), 0o600)
	_ = os.WriteFile(txtPath, []byte("SIBLING_TEXT_CONTENT\n"), 0o600)

	// Simulate Ghostty (triggers Kitty Graphics Protocol)
	bin := buildBinary(t)
	cmd := exec.Command(bin, dir)
	cmd.Env = append(os.Environ(), "TERM=xterm-ghostty")
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		t.Fatalf("pty.StartWithSize: %v", err)
	}
	s := &ptySession{t: t, cmd: cmd, f: ptmx}
	go func() {
		tmp := make([]byte, 4096)
		for {
			n, err := ptmx.Read(tmp)
			if n > 0 {
				s.mu.Lock()
				s.buf.Write(tmp[:n])
				s.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	s.waitFor("DIR:", 2*time.Second)
	s.waitFor("01_photo.jpg", 2*time.Second)

	// Open 01_photo.jpg with Enter
	s.send("\r")
	s.waitFor("\x1b_Ga=T,f=100,q=2,", 2*time.Second)

	// Step right (→) to 02_notes.txt: must clear Kitty image AND show sibling text
	s.send("\x1b[C")
	s.waitFor("\x1b_Ga=d,d=A,q=2\x1b\\", 2*time.Second)
	s.waitFor("SIBLING_TEXT_CONTENT", 2*time.Second)

	// Step left (←) back to 01_photo.jpg
	s.send("\x1b[D")
	s.waitFor("01_photo.jpg", 2*time.Second)

	// Press Home (\x1b[H) to return to DIR: view cleanly
	s.send("\x1b[H")
	s.waitFor("DIR:", 2*time.Second)

	s.send("q")
	s.waitExit(2 * time.Second)
}

func TestE2EPDFVisualToggleWithPdftoppm(t *testing.T) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("pdftoppm not installed")
	}
	dir := t.TempDir()
	pdfPath := filepath.Join(dir, "doc.pdf")

	// Minimal valid 1-page PDF 1.4
	var pb bytes.Buffer
	var offs []int
	pb.WriteString("%PDF-1.4\n")
	writeObj := func(num int, body string) {
		offs = append(offs, pb.Len())
		pb.WriteString(strings.Join([]string{
			strings.TrimSpace(strings.ReplaceAll("N 0 obj", "N", string(rune('0'+num)))),
			body,
			"endobj\n",
		}, "\n"))
	}
	stream := "BT /F1 12 Tf 72 720 Td (E2E_PDF_TEXT_OK) Tj ET"
	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	writeObj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>")
	writeObj(4, "<< /Length 47 >>\nstream\n"+stream+"\nendstream")
	writeObj(5, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	xref := pb.Len()
	pb.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for _, o := range offs {
		pb.WriteString(strings.ReplaceAll("0000000000", "0000000000", "") + "")
		_ = o
	}
	// Simpler: reuse exact fixed-width format via fmt
	_ = xref
	pdfRaw := "%PDF-1.4\n" +
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n" +
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n" +
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>\nendobj\n" +
		"4 0 obj\n<< /Length 47 >>\nstream\n" + stream + "\nendstream\nendobj\n" +
		"5 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n" +
		"trailer\n<< /Root 1 0 R >>\n%%EOF\n"
	_ = os.WriteFile(pdfPath, []byte(pdfRaw), 0o600)

	bin := buildBinary(t)
	cmd := exec.Command(bin, pdfPath)
	cmd.Env = append(os.Environ(), "TERM=xterm-ghostty")
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		t.Fatalf("pty.StartWithSize: %v", err)
	}
	s := &ptySession{t: t, cmd: cmd, f: ptmx}
	go func() {
		tmp := make([]byte, 4096)
		for {
			n, err := ptmx.Read(tmp)
			if n > 0 {
				s.mu.Lock()
				s.buf.Write(tmp[:n])
				s.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	// Verify PDF opens in text mode with v:visual hint
	s.waitFor("v:visual", 2*time.Second)

	// Press 'v' to switch to visual Kitty mode via pdftoppm
	s.send("v")
	s.waitFor("\x1b_Ga=T,f=100,q=2,", 4*time.Second)

	// Press 'v' again to return to text mode (must clear Kitty placement)
	s.send("v")
	s.waitFor("\x1b_Ga=d,d=A,q=2\x1b\\", 2*time.Second)

	s.send("q")
	s.waitExit(2 * time.Second)
}

func TestE2EMetadataPaneAndCatModes(t *testing.T) {
	bin := buildBinary(t)
	dir := t.TempDir()

	// Create a PNG image fixture
	pngPath := filepath.Join(dir, "icon.png")
	var pb bytes.Buffer
	_ = png.Encode(&pb, image.NewRGBA(image.Rect(0, 0, 12, 6)))
	_ = os.WriteFile(pngPath, pb.Bytes(), 0o600)

	// 1. Metadata JSON mode (-m --json)
	out, err := exec.Command(bin, "-m", "--json", pngPath).CombinedOutput()
	if err != nil {
		t.Fatalf("-m --json failed: %v\n%s", err, out)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("invalid JSON from -m --json: %v\n%s", err, out)
	}
	if parsed["format"] != "PNG" {
		t.Errorf("expected format=PNG, got %v", parsed["format"])
	}

	// 2. Pane mode (--lines 2-3)
	txtPath := filepath.Join(dir, "lines.txt")
	_ = os.WriteFile(txtPath, []byte("one\ntwo\nthree\nfour\n"), 0o600)
	paneOut, err := exec.Command(bin, "--no-color", "--lines", "2-3", txtPath).CombinedOutput()
	if err != nil {
		t.Fatalf("--lines failed: %v\n%s", err, paneOut)
	}
	if !strings.Contains(string(paneOut), "two") || !strings.Contains(string(paneOut), "three") || strings.Contains(string(paneOut), "four") {
		t.Errorf("unexpected --lines 2-3 output:\n%s", paneOut)
	}

	// 3. Piped stdin cat mode
	cmd := exec.Command(bin, "--no-color", "--cat")
	cmd.Stdin = strings.NewReader("piped-hello\n")
	catOut, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(catOut), "piped-hello") {
		t.Fatalf("piped --cat failed: %v\n%s", err, catOut)
	}

	// 4. CSV aligned Unicode table in --cat mode
	csvPath := filepath.Join(dir, "items.csv")
	_ = os.WriteFile(csvPath, []byte("item,qty\napple,10\nbanana,2\n"), 0o600)
	csvOut, err := exec.Command(bin, "--no-color", "--cat", csvPath).CombinedOutput()
	if err != nil || !strings.Contains(string(csvOut), "┌") || !strings.Contains(string(csvOut), "│ apple  │ 10  │") {
		t.Fatalf("CSV aligned table --cat failed: %v\n%s", err, csvOut)
	}
}

func TestE2EArchiveBrowseSiblingsAndHome(t *testing.T) {
	parentDir := t.TempDir()
	sonDir := filepath.Join(parentDir, "son")
	if err := os.MkdirAll(sonDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.zip", "b.zip", "c.zip"} {
		var zb bytes.Buffer
		zw := zip.NewWriter(&zb)
		w, _ := zw.Create("entry_" + strings.TrimSuffix(name, ".zip") + ".txt")
		_, _ = w.Write([]byte("content of " + name))
		_ = zw.Close()
		if err := os.WriteFile(filepath.Join(sonDir, name), zb.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := startPTY(t, "--no-color", parentDir)
	s.waitFor("son/", 2*time.Second)

	// Enter son/ directory
	s.send("\r")
	s.waitFor("a.zip", 2*time.Second)

	// Enter a.zip
	s.send("\r")
	s.waitFor("entry_a.txt", 2*time.Second)

	// Right arrow moves to sibling b.zip
	s.send("\x1b[C")
	s.waitFor("entry_b.txt", 2*time.Second)

	// Left arrow moves back to a.zip
	s.send("\x1b[D")
	s.waitFor("entry_a.txt", 2*time.Second)

	// Home exits archive back to son/ directory (does NOT exit filelens)
	s.send("\x1b[H")
	s.waitFor("c.zip", 2*time.Second)

	// First 'q' steps back from son/ to root dir; second 'q' quits cleanly
	s.reset()
	s.send("q")
	s.waitFor("son/", 2*time.Second)
	s.send("q")
	s.waitExit(2 * time.Second)
}

func TestE2EEPUBReaderCatAndMetadata(t *testing.T) {
	dir := t.TempDir()
	epubPath := filepath.Join(dir, "guide.epub")
	var eb bytes.Buffer
	zw := zip.NewWriter(&eb)
	mh := &zip.FileHeader{Name: "mimetype", Method: zip.Store}
	mw, _ := zw.CreateHeader(mh)
	_, _ = mw.Write([]byte("application/epub+zip"))
	cw, _ := zw.Create("META-INF/container.xml")
	_, _ = cw.Write([]byte(`<container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`))
	ow, _ := zw.Create("content.opf")
	_, _ = ow.Write([]byte(`<package><metadata><dc:title>Pocket Guide</dc:title><dc:creator>Ada</dc:creator></metadata><manifest><item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c1"/></spine></package>`))
	ch, _ := zw.Create("c1.xhtml")
	_, _ = ch.Write([]byte(`<html><body><h1>Intro</h1><p>Hello from FileLens EPUB reader.</p></body></html>`))
	_ = zw.Close()
	if err := os.WriteFile(epubPath, eb.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Interactive PTY reader renders chapter text with [wrap] enabled
	s := startPTY(t, "--no-color", epubPath)
	s.waitFor("Pocket Guide", 2*time.Second)
	s.waitFor("Hello from FileLens EPUB reader.", 2*time.Second)
	s.send("q")
	s.waitExit(2 * time.Second)

	// 2. Non-interactive --cat and -m --json
	bin := buildBinary(t)
	catOut, err := exec.Command(bin, "--no-color", "--cat", epubPath).CombinedOutput()
	if err != nil || !strings.Contains(string(catOut), "Hello from FileLens EPUB reader.") {
		t.Fatalf("EPUB --cat failed: %v\n%s", err, catOut)
	}
	metaOut, err := exec.Command(bin, "-m", "--json", epubPath).CombinedOutput()
	if err != nil || !strings.Contains(string(metaOut), `"format": "EPUB"`) {
		t.Fatalf("EPUB -m --json failed: %v\n%s", err, metaOut)
	}
}

func TestE2EHelpOverlaySpotPopupAndYank(t *testing.T) {
	dir := t.TempDir()
	goPath := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(goPath, []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := startPTY(t, "--no-color", dir)
	s.waitFor("sample.go", 2*time.Second)

	// 1. '?' opens Directory Browser Help overlay, '?' closes it
	s.send("?")
	s.waitFor("Directory Browser Help", 2*time.Second)
	s.send("?")
	time.Sleep(50 * time.Millisecond)

	// 2. 'i' opens quick metadata spot popup for sample.go, 'i' closes it
	s.send("i")
	s.waitFor("Info: sample.go", 2*time.Second)
	s.send("i")
	time.Sleep(50 * time.Millisecond)

	// 3. 'y' copies path and shows confirmation
	s.send("y")
	s.waitFor("copied path: sample.go", 2*time.Second)

	// 4. Open sample.go, open Pager Help with '?', close with Esc, 'q' returns to folder, second 'q' quits
	s.send("\r")
	s.waitFor("package main", 2*time.Second)
	s.send("?")
	s.waitFor("Pager Help", 2*time.Second)
	s.send("\x1b")
	time.Sleep(50 * time.Millisecond)
	s.send("q")
	s.waitFor("DIR:", 2*time.Second)
	s.send("q")
	s.waitExit(2 * time.Second)
}

func TestE2EDirectoryModesBareCLIAndMultiFileStepping(t *testing.T) {
	bin := buildBinary(t)
	dir := t.TempDir()

	pngPath := filepath.Join(dir, "01_pic.png")
	var pb bytes.Buffer
	_ = png.Encode(&pb, image.NewRGBA(image.Rect(0, 0, 6, 4)))
	if err := os.WriteFile(pngPath, pb.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	txtPath := filepath.Join(dir, "02_notes.txt")
	if err := os.WriteFile(txtPath, []byte("ALPHA_LINE\nBETA_FILTER_TARGET\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Directory -m --json and --cat modes
	dirMetaOut, err := exec.Command(bin, "-m", "--json", dir).CombinedOutput()
	if err != nil || !strings.Contains(string(dirMetaOut), `"format": "Directory"`) {
		t.Fatalf("directory -m --json failed: %v\n%s", err, dirMetaOut)
	}
	dirCatOut, err := exec.Command(bin, "--no-color", "--cat", dir).CombinedOutput()
	if err != nil || !strings.Contains(string(dirCatOut), "01_pic.png") || !strings.Contains(string(dirCatOut), "02_notes.txt") {
		t.Fatalf("directory --cat failed: %v\n%s", err, dirCatOut)
	}

	// 2. Multi-file --cat prints ==> file <== headers
	multiCat, err := exec.Command(bin, "--no-color", "--cat", txtPath, txtPath).CombinedOutput()
	if err != nil || !strings.Contains(string(multiCat), "==> "+txtPath+" <==") {
		t.Fatalf("multi-file --cat missing header: %v\n%s", err, multiCat)
	}

	// 3. Bare `fl` with no file args in an interactive PTY opens current working directory "."
	bareCmd := exec.Command(bin, "--no-color")
	bareCmd.Dir = dir
	bareCmd.Env = append(os.Environ(), "TERM=xterm-256color")
	ptmx, err := pty.StartWithSize(bareCmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		t.Fatalf("pty.StartWithSize bare fl: %v", err)
	}
	bareS := &ptySession{t: t, cmd: bareCmd, f: ptmx}
	go func() {
		tmp := make([]byte, 4096)
		for {
			n, rerr := ptmx.Read(tmp)
			if n > 0 {
				bareS.mu.Lock()
				bareS.buf.Write(tmp[:n])
				bareS.mu.Unlock()
			}
			if rerr != nil {
				return
			}
		}
	}()
	bareS.waitFor("DIR:", 2*time.Second)
	bareS.waitFor("01_pic.png", 2*time.Second)
	bareS.send("q")
	bareS.waitExit(2 * time.Second)

	// 4. Multi-file interactive stepping ('}' from image viewer into text pager, filter + Esc clear)
	ms := startPTY(t, "--no-color", pngPath, txtPath)
	ms.waitFor("01_pic.png", 2*time.Second)
	ms.send("}")
	ms.waitFor("ALPHA_LINE", 2*time.Second)
	ms.waitFor("(2/2)", 2*time.Second)

	// Filter to BETA_FILTER_TARGET, then press Esc to clear filter and reveal ALPHA_LINE again
	ms.send("fBETA_FILTER_TARGET\r")
	ms.waitFor("[filter:BETA_FILTER_TARGET (1)]", 2*time.Second)
	ms.send("\x1b")
	ms.waitFor("filter cleared", 2*time.Second)

	// '{' steps back to 01_pic.png, then 'q' exits
	ms.send("{")
	ms.waitFor("01_pic.png", 2*time.Second)
	ms.send("q")
	ms.waitExit(2 * time.Second)
}

func TestE2EPluginSystemDrawerPersistenceAndCLIOverrides(t *testing.T) {
	bin := buildBinary(t)
	xdgDir := t.TempDir()
	workDir := t.TempDir()
	xdgEnv := []string{"XDG_CONFIG_HOME=" + xdgDir}

	// 1. --list-plugins --json reports built-in plugins and XDG config.json path
	lpCmd := exec.Command(bin, "--list-plugins", "--json")
	lpCmd.Env = append(os.Environ(), xdgEnv...)
	lpOut, err := lpCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("--list-plugins --json failed: %v\n%s", err, lpOut)
	}
	var report struct {
		ConfigPath string `json:"config_path"`
		Plugins    []struct {
			ID      string `json:"id"`
			Enabled bool   `json:"enabled"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(lpOut, &report); err != nil {
		t.Fatalf("unmarshal --list-plugins --json: %v\n%s", err, lpOut)
	}
	wantCfgPath := filepath.Join(xdgDir, "filelens", "config.json")
	if report.ConfigPath != wantCfgPath || len(report.Plugins) < 10 {
		t.Fatalf("unexpected --list-plugins report: path=%q count=%d", report.ConfigPath, len(report.Plugins))
	}

	// 2. Interactive 'P' Plugins drawer: toggle csv_table OFF, verify live re-render and 0600 config.json persistence
	csvPath := filepath.Join(workDir, "metrics.csv")
	if err := os.WriteFile(csvPath, []byte("service,latency\napi,12\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s1 := startPTYWithEnv(t, xdgEnv, "--no-color", csvPath)
	// Initially csv_table is enabled -> renders Unicode box-drawing table
	s1.waitFor("┌", 2*time.Second)

	// Press 'P' to open Plugins & Mods drawer
	s1.send("P")
	s1.waitFor("FileLens Plugins & Mods", 2*time.Second)
	s1.waitFor("csv_table", 2*time.Second)

	// Step down past the 6 Format Inspectors to csv_table (7th selectable plugin, index 6)
	s1.send("jjjjjj")
	s1.waitFor("> [x] csv_table", 2*time.Second)

	// Toggle csv_table off with Space and verify save confirmation
	s1.send(" ")
	s1.waitFor("csv_table disabled (saved to", 2*time.Second)
	s1.waitFor("> [ ] csv_table", 2*time.Second)

	// Close drawer with Esc -> pager immediately re-renders raw CSV without box borders
	s1.send("\x1b")
	s1.waitFor("service,latency", 2*time.Second)
	s1.send("q")
	s1.waitExit(2 * time.Second)

	// Verify ~/.config/filelens/config.json exists with 0600 mode and csv_table.enabled == false
	fi, err := os.Stat(wantCfgPath)
	if err != nil {
		t.Fatalf("expected persisted config.json at %s: %v", wantCfgPath, err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("expected 0600 config.json permissions, got %04o", fi.Mode().Perm())
	}
	rawCfg, err := os.ReadFile(wantCfgPath)
	if err != nil || !strings.Contains(string(rawCfg), `"csv_table"`) || !strings.Contains(string(rawCfg), `"enabled": false`) {
		t.Fatalf("unexpected persisted config.json:\n%s", rawCfg)
	}

	// 3. Re-launch fresh process with same XDG_CONFIG_HOME -> csv_table remains disabled!
	catCmd := exec.Command(bin, "--no-color", "--cat", csvPath)
	catCmd.Env = append(os.Environ(), xdgEnv...)
	catOut, err := catCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("--cat after persisted disable failed: %v\n%s", err, catOut)
	}
	if strings.Contains(string(catOut), "┌") || !strings.Contains(string(catOut), "service,latency") {
		t.Fatalf("expected persisted csv_table=false in fresh process, got:\n%s", catOut)
	}

	// 4. --plugins csv_table CLI flag overrides persisted config.json
	overrideCmd := exec.Command(bin, "--no-color", "--plugins", "csv_table", "--cat", csvPath)
	overrideCmd.Env = append(os.Environ(), xdgEnv...)
	overrideOut, err := overrideCmd.CombinedOutput()
	if err != nil || !strings.Contains(string(overrideOut), "┌") {
		t.Fatalf("expected --plugins csv_table to override config.json, err=%v out=\n%s", err, overrideOut)
	}
}

func TestE2EOCRPluginPicgrepInteractiveBoxesCatAndMeta(t *testing.T) {
	bin := buildBinary(t)
	dir := t.TempDir()
	xdgDir := t.TempDir()

	// Create deterministic fake picgrep binary emitting realistic RapidOCR JSON spans
	fakePicgrep := filepath.Join(dir, "picgrep")
	script := `#!/bin/sh
cat <<'EOF'
[
  {
    "path": "screen.png",
    "blake3": "deadbeef",
    "matched_boxes": [],
    "outputs": {
      "ocr/english": {
        "ocr_spans": [
          {"text": "Error 500", "box": [0.08, 0.06, 0.42, 0.14], "conf": 0.97},
          {"text": "INV-9042",  "box": [0.60, 0.80, 0.88, 0.88], "conf": 0.93}
        ]
      }
    }
  }
]
EOF
`
	if err := os.WriteFile(fakePicgrep, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	pngPath := filepath.Join(dir, "screenshot.png")
	var pb bytes.Buffer
	_ = png.Encode(&pb, image.NewRGBA(image.Rect(0, 0, 32, 24)))
	if err := os.WriteFile(pngPath, pb.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	ocrEnv := []string{
		"XDG_CONFIG_HOME=" + xdgDir,
		"FILELENS_PICGREP=" + fakePicgrep,
	}

	// 1. --ocr --cat emits clean reading-order OCR text lines for Unix pipes
	catCmd := exec.Command(bin, "--no-color", "--ocr", "--cat", pngPath)
	catCmd.Env = append(os.Environ(), ocrEnv...)
	catOut, err := catCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("--ocr --cat failed: %v\n%s", err, catOut)
	}
	if !strings.Contains(string(catOut), "Error 500") || !strings.Contains(string(catOut), "INV-9042") {
		t.Fatalf("unexpected --ocr --cat output:\n%s", catOut)
	}

	// 2. -m --ocr --json enriches image metadata with ocr_backend, ocr_pack, ocr_spans, ocr_regions, and ocr_text
	metaCmd := exec.Command(bin, "-m", "--ocr", "--json", pngPath)
	metaCmd.Env = append(os.Environ(), ocrEnv...)
	metaOut, err := metaCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("-m --ocr --json failed: %v\n%s", err, metaOut)
	}
	for _, want := range []string{`"ocr_backend": "picgrep"`, `"ocr_pack": "ocr/english"`, `"ocr_spans": "2"`, `@top-left`, `INV-9042`} {
		if !strings.Contains(string(metaOut), want) {
			t.Errorf("-m --ocr --json missing %s:\n%s", want, metaOut)
		}
	}

	// 3. Interactive image viewer: 'b' toggles picgrep bounding-box overlay, 'o' opens searchable OCR text pager
	s := startPTYWithEnv(t, ocrEnv, "--no-color", pngPath)
	s.waitFor("o:ocr", 2*time.Second)
	s.waitFor("b:box", 2*time.Second)

	// Toggle bounding boxes ON -> shows [ocr:2] badge and status message
	s.send("b")
	s.waitFor("OCR boxes: 2 span(s) via picgrep", 2*time.Second)
	s.send("b")
	s.waitFor("overlay hidden", 2*time.Second)

	// Open searchable OCR pager with 'o', search for /INV-9042, return to image with 'o', quit with 'q'
	s.send("o")
	s.waitFor("Detected Spans", 2*time.Second)
	s.waitFor("@top-left", 2*time.Second)
	s.send("/INV-9042\r")
	s.waitFor("[1/2]", 2*time.Second)
	s.send("o")
	s.waitFor("screenshot.png", 2*time.Second)
	s.send("q")
	s.waitExit(2 * time.Second)

	// 4. Scanned PDF: -m --ocr --json, --ocr --cat, and visual PDF 'b' boxes + 'P' drawer page preservation
	if _, err := exec.LookPath("pdftoppm"); err == nil {
		scanPDFPath := filepath.Join(dir, "scanned.pdf")
		scanRaw := "%PDF-1.4\n" +
			"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n" +
			"2 0 obj\n<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>\nendobj\n" +
			"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>\nendobj\n" +
			"4 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>\nendobj\n" +
			"trailer\n<< /Root 1 0 R >>\n%%EOF\n"
		if err := os.WriteFile(scanPDFPath, []byte(scanRaw), 0o600); err != nil {
			t.Fatal(err)
		}

		pdfMetaCmd := exec.Command(bin, "-m", "--ocr", "--json", scanPDFPath)
		pdfMetaCmd.Env = append(os.Environ(), ocrEnv...)
		pdfMetaOut, err := pdfMetaCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("scanned PDF -m --ocr --json failed: %v\n%s", err, pdfMetaOut)
		}
		for _, want := range []string{`"ocr_pages": "2/2"`, `"ocr_spans": "4"`, `INV-9042`} {
			if !strings.Contains(string(pdfMetaOut), want) {
				t.Errorf("scanned PDF -m --ocr --json missing %s:\n%s", want, pdfMetaOut)
			}
		}

		sp := startPTYWithEnv(t, append(ocrEnv, "FILELENS_OCR=1"), "--no-color", scanPDFPath)
		sp.waitFor("v:visual", 2*time.Second)
		sp.send("v")
		sp.waitFor("[Page 1/2]", 3*time.Second)
		sp.send("n")
		sp.waitFor("[Page 2/2]", 3*time.Second)
		sp.send("b")
		sp.waitFor("OCR boxes: 2 span(s) via picgrep", 3*time.Second)
		sp.send("P")
		sp.waitFor("FileLens Plugins & Mods", 2*time.Second)
		sp.send("P")
		sp.waitFor("[Page 2/2]", 3*time.Second)
		sp.send("q")
		sp.waitExit(2 * time.Second)
	}
}

func TestE2ENestedQBackNavigation(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "deep")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(sub, "note.txt")
	if err := os.WriteFile(note, []byte("DEEP_NOTE_CONTENT\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Nested folder -> file -> 'q' backs out one level at a time until root exits
	s := startPTY(t, "--no-color", dir)
	s.waitFor("deep/", 2*time.Second)
	s.send("\r")
	s.waitFor("note.txt", 2*time.Second)
	s.send("\r")
	s.waitFor("DEEP_NOTE_CONTENT", 2*time.Second)

	// First 'q' exits the file back to deep/
	s.reset()
	s.send("q")
	s.waitFor("note.txt", 2*time.Second)
	// Second 'q' exits deep/ back to root dir
	s.reset()
	s.send("q")
	s.waitFor("deep/", 2*time.Second)
	// Third 'q' exits filelens
	s.send("q")
	s.waitExit(2 * time.Second)

	// 2. Opening a file directly: single 'q' exits immediately
	s2 := startPTY(t, "--no-color", note)
	s2.waitFor("DEEP_NOTE_CONTENT", 2*time.Second)
	s2.send("q")
	s2.waitExit(2 * time.Second)
}

func TestE2EFolderGraphJSON(t *testing.T) {
	bin := buildBinary(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Demo\nLine 2\nLine 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "app.go"), []byte("package sub\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := exec.Command(bin, "--graph", "--depth", "2", "--peek", "2", "-m", dir).CombinedOutput()
	if err != nil {
		t.Fatalf("fl --graph failed: %v\n%s", err, out)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("invalid graph JSON: %v\n%s", err, out)
	}
	sOut := string(out)
	for _, want := range []string{`"schema_version": 1`, `"README.md"`, `"app.go"`, `"Markdown"`, `"# Demo\nLine 2\n"`, `"peek_truncated": true`} {
		if !strings.Contains(sOut, want) {
			t.Errorf("graph JSON missing %s:\n%s", want, sOut)
		}
	}
}
