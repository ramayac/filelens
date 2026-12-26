package pager

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/guard"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/lang/csv"
	"github.com/ramayac/filelens/internal/lang/golang"
	jsonlang "github.com/ramayac/filelens/internal/lang/json"
	"github.com/ramayac/filelens/internal/lang/markdown"
	"github.com/ramayac/filelens/internal/term"
)

type failingTransformLang struct {
	lang.Plain
}

func (failingTransformLang) ToggleKey() rune                  { return 'p' }
func (failingTransformLang) ToggleLabel() string              { return "fail" }
func (failingTransformLang) Transform([]byte) ([]byte, error) { return nil, errors.New("boom") }

func TestRenderRangePaneMode(t *testing.T) {
	buf := buffer.FromBytes("test.go", []byte("package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n"))
	cfg := config.Default()
	cfg.NoColor = true
	var out bytes.Buffer
	if err := RenderRange(&out, buf, golang.New(), cfg, 3, 4); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "3 │ func main() {") || !strings.Contains(got, "4 │     println(\"hi\")") {
		t.Errorf("unexpected pane output:\n%s", got)
	}
	if strings.Contains(got, "package main") {
		t.Error("line 1 should not be in range 3-4")
	}
}

func TestDeterministicViewportSnapshot(t *testing.T) {
	src := "# Title 🚀\n\nSee [Guide](guide.md) for details.\n"
	buf := buffer.FromBytes("doc.md", []byte(src))
	cfg := config.Default()
	p := New(buf, markdown.New(), cfg, Options{})

	var frame bytes.Buffer
	if err := p.RenderFrame(&frame, 80, 10); err != nil {
		t.Fatal(err)
	}
	s := frame.String()
	if !strings.Contains(s, "Title 🚀") {
		t.Errorf("expected emoji title in frame: %q", s)
	}
	if !strings.Contains(s, "doc.md") || !strings.Contains(s, "Markdown") {
		t.Errorf("expected status bar metadata in frame: %q", s)
	}
	if len(p.visibleLinks) != 1 || p.visibleLinks[0].Target != "guide.md" {
		t.Errorf("expected 1 visible link, got %+v", p.visibleLinks)
	}

	// Tab focuses the link, Enter follows it
	p.handleKey(term.KeyEvent{Kind: term.KeyTab}, 9)
	res, done := p.handleKey(term.KeyEvent{Kind: term.KeyEnter}, 9)
	if !done || res.Action != ActionFollowLink || res.Link.Target != "guide.md" {
		t.Errorf("expected ActionFollowLink(guide.md), got %+v done=%v", res, done)
	}
}

func TestSoftWrapAndMultilineSlicePreservesState(t *testing.T) {
	// 1. Soft-wrap splits a long line across multiple rows
	longLine := strings.Repeat("abcdefghij", 4) // 40 cols
	buf := buffer.FromBytes("wrap.txt", []byte(longLine+"\n"))
	cfg := config.Default()
	cfg.NoColor = true
	cfg.LineNumbers = false
	cfg.Wrap = true
	p := New(buf, golang.New(), cfg, Options{})
	var frame bytes.Buffer
	if err := p.RenderFrame(&frame, 20, 6); err != nil {
		t.Fatal(err)
	}
	// Both halves of the wrapped line must appear in the 20-col viewport
	if !strings.Contains(frame.String(), "abcdefghijabcdefghij\x1b[K\r\nabcdefghijabcdefghij") {
		t.Errorf("expected soft-wrapped continuation row, got:\n%q", frame.String())
	}

	// 2. Long line inside a Go block comment keeps TkComment ANSI color when truncated
	commentSrc := "/* open\n" + strings.Repeat("still inside block comment ", 5) + "\n*/\n"
	cBuf := buffer.FromBytes("c.go", []byte(commentSrc))
	cCfg := config.Default()
	cCfg.LineNumbers = false
	cp := New(cBuf, golang.New(), cCfg, Options{})
	var cFrame bytes.Buffer
	if err := cp.RenderFrame(&cFrame, 30, 6); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cFrame.String(), "\x1b[38;5;242mstill inside block comment") {
		t.Errorf("expected multiline comment color on truncated line, got:\n%q", cFrame.String())
	}
}

func TestHomeKeyNavigation(t *testing.T) {
	buf := buffer.FromBytes("data.json", []byte("{\n  \"a\": 1\n}\n"))

	// 1. In Browse Mode, Home returns to parent directory view
	cfgBrowse := config.Default()
	cfgBrowse.Browse = true
	pBrowse := New(buf, golang.New(), cfgBrowse, Options{})
	res, done := pBrowse.handleKey(term.KeyEvent{Kind: term.KeyHome}, 20)
	if !done || res.Action != ActionOpenParentDir {
		t.Errorf("Browse Mode Home: got (%+v, done=%v), want ActionOpenParentDir", res, done)
	}

	// 2. With history (CanBack=true), Home navigates back to previous page
	pBack := New(buf, golang.New(), config.Default(), Options{CanBack: true})
	res, done = pBack.handleKey(term.KeyEvent{Kind: term.KeyHome}, 20)
	if !done || res.Action != ActionBack {
		t.Errorf("CanBack Home: got (%+v, done=%v), want ActionBack", res, done)
	}

	// 3. Standalone single-file mode without history, Home jumps to line 0
	pSolo := New(buf, golang.New(), config.Default(), Options{StartLine: 2})
	res, done = pSolo.handleKey(term.KeyEvent{Kind: term.KeyHome}, 20)
	if done || pSolo.topLine != 0 {
		t.Errorf("Standalone Home: got (done=%v, topLine=%d), want (false, 0)", done, pSolo.topLine)
	}
}

func TestSearchAndFilter(t *testing.T) {
	buf := buffer.FromBytes("log.txt", []byte("INFO start\nERROR boom\nINFO ok\nERROR again\n"))
	p := New(buf, golang.New(), config.Default(), Options{})
	p.searchQuery = "error" // smartcase -> case-insensitive
	if !p.jumpMatch(1) || p.topLine != 1 {
		t.Errorf("expected jump to line 1, got %d", p.topLine)
	}
	if !p.jumpMatch(1) || p.topLine != 3 {
		t.Errorf("expected jump to line 3, got %d", p.topLine)
	}

	p.filterQuery = "ERROR"
	p.rebuildFilter()
	if p.viewLineCount() != 2 {
		t.Errorf("expected 2 filtered lines, got %d", p.viewLineCount())
	}
	if p.realLineIndex(0) != 1 || p.realLineIndex(1) != 3 || p.realLineIndex(99) != 0 {
		t.Errorf("unexpected realLineIndex with filter: %d %d %d", p.realLineIndex(0), p.realLineIndex(1), p.realLineIndex(99))
	}
}

func TestRenderCatAndNumDigits(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 105; i++ {
		sb.WriteString("line\n")
	}
	buf := buffer.FromBytes("many.go", []byte(sb.String()))
	cfg := config.Default()
	cfg.NoColor = true
	var out bytes.Buffer
	if err := RenderCat(&out, buf, golang.New(), cfg); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "  1 │ line") || !strings.Contains(got, "105 │ line") {
		t.Errorf("unexpected RenderCat output (len=%d)", len(got))
	}
	if numDigits(0) != 1 || numDigits(9) != 1 || numDigits(1000) != 4 {
		t.Errorf("unexpected numDigits results: %d %d %d", numDigits(0), numDigits(9), numDigits(1000))
	}
}

func TestHandleKeyScrollingPromptsAndActions(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		if i == 10 || i == 25 {
			sb.WriteString("MATCH target line\n")
		} else {
			sb.WriteString("regular line\n")
		}
	}
	buf := buffer.FromBytes("notes.txt", []byte(sb.String()))
	cfg := config.Default()
	p := New(buf, golang.New(), cfg, Options{
		CanBack:     true,
		CanForward:  true,
		MultiFile:   true,
		AllowVisual: true,
	})

	// Basic vertical & horizontal movement
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'j'}, 10)
	p.handleKey(term.KeyEvent{Kind: term.KeyDown}, 10)
	p.handleKey(term.KeyEvent{Kind: term.KeyUp}, 10)
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'k'}, 10)
	p.handleKey(term.KeyEvent{Kind: term.KeyPgDn}, 10)
	p.handleKey(term.KeyEvent{Kind: term.KeyPgUp}, 10)
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: ' '}, 10)
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'b'}, 10)
	p.handleKey(term.KeyEvent{Kind: term.KeyRight}, 10)
	if p.horizCol != 4 {
		t.Errorf("expected horizCol=4 after Right, got %d", p.horizCol)
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyLeft}, 10)
	if p.horizCol != 0 {
		t.Errorf("expected horizCol=0 after Left, got %d", p.horizCol)
	}

	// Bottom (G / End) and Top (g)
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'G'}, 10)
	if !p.follow || p.topLine != 30 {
		t.Errorf("expected follow=true topLine=30 after G, got follow=%v top=%d", p.follow, p.topLine)
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'g'}, 10)
	if p.follow || p.topLine != 0 {
		t.Errorf("expected follow=false topLine=0 after g, got follow=%v top=%d", p.follow, p.topLine)
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyEnd}, 10)
	if !p.follow {
		t.Error("expected follow=true after End")
	}

	// Toggles: line numbers & wrap
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'l'}, 10)
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'w'}, 10)
	if p.cfg.LineNumbers || !p.cfg.Wrap {
		t.Errorf("expected LineNumbers=false Wrap=true, got %v %v", p.cfg.LineNumbers, p.cfg.Wrap)
	}

	// Search prompt: type "matchx", backspace, enter -> jumps to match, n/N navigate
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'g'}, 10)
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: '/'}, 10)
	for _, r := range "matchx" {
		p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: r}, 10)
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyBackspace}, 10)
	p.handleKey(term.KeyEvent{Kind: term.KeyEnter}, 10)
	if p.searchQuery != "match" || p.topLine != 10 {
		t.Errorf("expected searchQuery=match topLine=10, got %q %d", p.searchQuery, p.topLine)
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'n'}, 10)
	if p.topLine != 25 {
		t.Errorf("expected n to jump to 25, got %d", p.topLine)
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'N'}, 10)
	if p.topLine != 10 {
		t.Errorf("expected N to jump back to 10, got %d", p.topLine)
	}

	// Filter prompt + cancel via Esc + apply via Enter
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'f'}, 10)
	p.handleKey(term.KeyEvent{Kind: term.KeyEsc}, 10)
	if p.mode != modeNormal {
		t.Error("expected Esc to exit filter prompt")
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'f'}, 10)
	for _, r := range "MATCH" {
		p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: r}, 10)
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyEnter}, 10)
	if p.viewLineCount() != 2 {
		t.Errorf("expected 2 filtered lines, got %d", p.viewLineCount())
	}

	// Navigation actions
	if res, done := p.handleKey(term.KeyEvent{Kind: term.KeyCtrlO}, 10); !done || res.Action != ActionBack {
		t.Errorf("CtrlO: got %+v %v", res, done)
	}
	if res, done := p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: '['}, 10); !done || res.Action != ActionBack {
		t.Errorf("[: got %+v %v", res, done)
	}
	if res, done := p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: ']'}, 10); !done || res.Action != ActionForward {
		t.Errorf("]: got %+v %v", res, done)
	}
	if res, done := p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: '}'}, 10); !done || res.Action != ActionNextFile {
		t.Errorf("}: got %+v %v", res, done)
	}
	if res, done := p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: '{'}, 10); !done || res.Action != ActionPrevFile {
		t.Errorf("{: got %+v %v", res, done)
	}
	if res, done := p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'v'}, 10); !done || res.Action != ActionToggleVisual {
		t.Errorf("v: got %+v %v", res, done)
	}
	if res, done := p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'q'}, 10); !done || res.Action != ActionQuit {
		t.Errorf("q: got %+v %v", res, done)
	}
	if res, done := p.handleKey(term.KeyEvent{Kind: term.KeyCtrlC}, 10); !done || res.Action != ActionQuit {
		t.Errorf("CtrlC: got %+v %v", res, done)
	}

	// Browse mode siblings & parent dir via Left/Right/u
	cfgBrowse := config.Default()
	cfgBrowse.Browse = true
	pb := New(buf, golang.New(), cfgBrowse, Options{})
	if res, done := pb.handleKey(term.KeyEvent{Kind: term.KeyLeft}, 10); !done || res.Action != ActionPrevSibling {
		t.Errorf("Browse Left: got %+v %v", res, done)
	}
	if res, done := pb.handleKey(term.KeyEvent{Kind: term.KeyRight}, 10); !done || res.Action != ActionNextSibling {
		t.Errorf("Browse Right: got %+v %v", res, done)
	}
	if res, done := pb.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'u'}, 10); !done || res.Action != ActionOpenParentDir {
		t.Errorf("Browse u: got %+v %v", res, done)
	}
}

func TestHandleKeyTransformAndMouseLinkClick(t *testing.T) {
	// 1. JSON pretty-print toggle on & off via 'p'
	jBuf := buffer.FromBytes("data.json", []byte(`{"b":2,"a":1}`))
	jp := New(jBuf, jsonlang.New(), config.Default(), Options{})
	jp.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'p'}, 10)
	if !jp.transformed || jp.buf.LineCount() < 3 {
		t.Fatalf("expected pretty-printed JSON with >=3 lines, transformed=%v lines=%d", jp.transformed, jp.buf.LineCount())
	}
	jp.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'p'}, 10)
	if jp.transformed || jp.buf.LineCount() != 1 {
		t.Fatalf("expected toggle back to original JSON, transformed=%v lines=%d", jp.transformed, jp.buf.LineCount())
	}

	// Transform error reports statusMsg without toggling transformed
	badBuf := buffer.FromBytes("bad.json", []byte(`{invalid`))
	bp := New(badBuf, failingTransformLang{}, config.Default(), Options{})
	bp.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'p'}, 10)
	if bp.transformed || !strings.Contains(bp.statusMsg, "transform error") {
		t.Errorf("expected transform error status, got transformed=%v msg=%q", bp.transformed, bp.statusMsg)
	}

	// 2. Markdown ShiftTab and mouse click on link row
	mBuf := buffer.FromBytes("doc.md", []byte("# Heading\nSee [One](one.md) and [Two](two.md)\n"))
	mp := New(mBuf, markdown.New(), config.Default(), Options{})
	var frame bytes.Buffer
	_ = mp.RenderFrame(&frame, 80, 10)
	mp.handleKey(term.KeyEvent{Kind: term.KeyShiftTab}, 9)
	if mp.focusedLink != 1 {
		t.Errorf("expected ShiftTab to wrap to last link (1), got %d", mp.focusedLink)
	}
	res, done := mp.handleKey(term.KeyEvent{Kind: term.KeyMouseClick, MouseY: 1}, 9)
	if !done || res.Action != ActionFollowLink || res.Link.Target != "one.md" {
		t.Errorf("expected mouse click on row 1 to follow one.md, got %+v done=%v", res, done)
	}
}

func TestWordWrapBreaksAtWordBoundaries(t *testing.T) {
	buf := buffer.FromBytes("a.txt", []byte("The quick brown fox jumps over the lazy dog\n"))
	cfg := config.Default()
	cfg.NoColor = true
	cfg.LineNumbers = false
	cfg.Wrap = true
	p := New(buf, lang.Plain{}, cfg, Options{})
	var frame bytes.Buffer
	if err := p.RenderFrame(&frame, 16, 6); err != nil {
		t.Fatal(err)
	}
	got := frame.String()
	if !strings.Contains(got, "The quick brown\x1b[K\r\nfox jumps over\x1b[K\r\nthe lazy dog") {
		t.Errorf("expected word-wrapped rows, got:\n%q", got)
	}
	if !strings.Contains(got, "[wrap]") {
		t.Errorf("expected [wrap] indicator in status bar, got:\n%q", got)
	}
}

func TestHelpOverlayYankAndSearchCounter(t *testing.T) {
	buf := buffer.FromBytes("/tmp/demo.go", []byte("alpha\nmatch one\nbeta\nmatch two\n"))
	cfg := config.Default()
	cfg.NoColor = true
	p := New(buf, golang.New(), cfg, Options{})
	var clip bytes.Buffer
	p.copyOut = &clip

	// 1. Search shows [1/2] then [2/2] match counter
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: '/'}, 2)
	for _, r := range "match" {
		p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: r}, 2)
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyEnter}, 2)
	var f1 bytes.Buffer
	_ = p.RenderFrame(&f1, 80, 3)
	if !strings.Contains(f1.String(), "[1/2]") {
		t.Errorf("expected [1/2] search counter, got:\n%q", f1.String())
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'n'}, 2)
	var f2 bytes.Buffer
	_ = p.RenderFrame(&f2, 80, 3)
	if !strings.Contains(f2.String(), "[2/2]") {
		t.Errorf("expected [2/2] search counter, got:\n%q", f2.String())
	}

	// 2. '?' opens help overlay and 'q' dismisses it instead of quitting
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: '?'}, 10)
	var fh bytes.Buffer
	_ = p.RenderFrame(&fh, 80, 20)
	if !strings.Contains(fh.String(), "Pager Help") {
		t.Errorf("expected Pager Help overlay, got:\n%q", fh.String())
	}
	if _, done := p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'q'}, 10); done || p.showHelp {
		t.Errorf("expected q to close help overlay without quitting: done=%v showHelp=%v", done, p.showHelp)
	}

	// 3. 'y' writes OSC 52 sequence and sets statusMsg
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'y'}, 10)
	if !strings.HasPrefix(clip.String(), "\x1b]52;c;") || !strings.Contains(p.statusMsg, "copied path: demo.go") {
		t.Errorf("expected OSC52 copy and statusMsg, got clip=%q msg=%q", clip.String(), p.statusMsg)
	}
}

func TestPagerRefreshAndDeletedAncestor(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c", "d", "e")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	filePath := filepath.Join(deep, "notes.txt")
	var initial strings.Builder
	for i := 1; i <= 20; i++ {
		initial.WriteString("line\n")
	}
	if err := os.WriteFile(filePath, []byte(initial.String()), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	buf, err := buffer.OpenFile(filePath)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	defer buf.Close()

	cfg := config.Default()
	cfg.NoColor = true
	p := New(buf, lang.Plain{}, cfg, Options{StartLine: 15})

	// 1. Modify & shrink file on disk, press 'r' -> reloads and clamps topLine.
	if err := os.WriteFile(filePath, []byte("updated 1\nupdated 2\n"), 0o600); err != nil {
		t.Fatalf("WriteFile updated: %v", err)
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'r'}, 10)
	if p.statusMsg != "reloaded" {
		t.Errorf("expected reloaded status, got %q", p.statusMsg)
	}
	if p.topLine != 0 {
		t.Errorf("expected topLine clamped to 0 after shrink, got %d", p.topLine)
	}
	if got := string(p.origBuf.Line(0)); got != "updated 1" {
		t.Errorf("expected reloaded line 0 = %q, got %q", "updated 1", got)
	}

	// 2. Delete top ancestor 5 levels up ("a"), press 'r' -> keeps cached copy and warns.
	if err := os.RemoveAll(filepath.Join(root, "a")); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'r'}, 10)
	if !strings.Contains(p.statusMsg, "file deleted on disk") {
		t.Errorf("expected deleted warning, got %q", p.statusMsg)
	}
	if got := string(p.origBuf.Line(0)); got != "updated 1" {
		t.Errorf("expected cached copy preserved, got %q", got)
	}

	// 3. In-memory buffer refuses reload cleanly.
	memBuf := buffer.FromBytes("stdin", []byte("hello\n"))
	pMem := New(memBuf, lang.Plain{}, cfg, Options{})
	pMem.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'r'}, 10)
	if pMem.statusMsg != "cannot reload in-memory buffer" {
		t.Errorf("expected in-memory message, got %q", pMem.statusMsg)
	}
}

func TestMarkdownStrictLinksAndClipboardCopy(t *testing.T) {
	wantOSC52 := func(text string) string {
		return "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x07"
	}

	src := strings.Join([]string{
		"# Doc",
		"```md",
		"[fenced](ignored.md)",
		"```",
		"Open [Guide](guide.md) or [Site](https://example.com) or [Docs](docs.v1).",
	}, "\n") + "\n"

	buf := buffer.FromBytes("/tmp/doc.md", []byte(src))
	cfg := config.Default()
	cfg.NoColor = true
	p := New(buf, markdown.New(), cfg, Options{})

	var oscOut bytes.Buffer
	p.copyOut = &oscOut

	var frame bytes.Buffer
	if err := p.RenderFrame(&frame, 100, 12); err != nil {
		t.Fatal(err)
	}

	// Fenced code block link must be ignored; only the 3 links on line 4 should appear.
	if len(p.visibleLinks) != 3 {
		t.Fatalf("expected 3 visible links (skipping fence), got %d: %+v", len(p.visibleLinks), p.visibleLinks)
	}

	// Focus 1st link (guide.md): 'y' copies link target with exact OSC 52 payload,
	// Esc clears focus so 'y' copies file path.
	p.handleKey(term.KeyEvent{Kind: term.KeyTab}, 11)
	frame.Reset()
	if err := p.RenderFrame(&frame, 100, 12); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(frame.String(), "link [1/3]: guide.md") {
		t.Errorf("expected focused link banner in --no-color status bar, got: %q", frame.String())
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'y'}, 11)
	if oscOut.String() != wantOSC52("guide.md") || p.statusMsg != "copied link: guide.md" {
		t.Errorf("expected OSC 52 link copy, status=%q out=%q", p.statusMsg, oscOut.String())
	}

	p.handleKey(term.KeyEvent{Kind: term.KeyEsc}, 11)
	if p.focusedLink != -1 {
		t.Errorf("expected Esc to clear focusedLink, got %d", p.focusedLink)
	}
	oscOut.Reset()
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'y'}, 11)
	if oscOut.String() != wantOSC52("/tmp/doc.md") || p.statusMsg != "copied path: doc.md" {
		t.Errorf("expected y after Esc to copy file path, status=%q out=%q", p.statusMsg, oscOut.String())
	}

	// Tab twice to reach https://example.com -> Enter copies exact URL via OSC 52 without exiting.
	p.handleKey(term.KeyEvent{Kind: term.KeyTab}, 11)
	p.handleKey(term.KeyEvent{Kind: term.KeyTab}, 11)
	oscOut.Reset()
	res, done := p.handleKey(term.KeyEvent{Kind: term.KeyEnter}, 11)
	if done {
		t.Errorf("expected external URL Enter to stay in pager, got res=%+v", res)
	}
	if oscOut.String() != wantOSC52("https://example.com") || p.statusMsg != "copied URL: https://example.com" {
		t.Errorf("expected OSC 52 URL copy, status=%q out=%q", p.statusMsg, oscOut.String())
	}

	// Tab once more to reach docs.v1 -> Enter delegates local link to nav.Resolve (ActionFollowLink).
	p.handleKey(term.KeyEvent{Kind: term.KeyTab}, 11)
	res, done = p.handleKey(term.KeyEvent{Kind: term.KeyEnter}, 11)
	if !done || res.Action != ActionFollowLink || res.Link.Target != "docs.v1" {
		t.Errorf("expected local link docs.v1 to delegate to ActionFollowLink, got res=%+v done=%v", res, done)
	}

	// Viewport/mode changes clear focusedLink.
	for _, ev := range []term.KeyEvent{
		{Kind: term.KeyRune, Rune: 'j'},
		{Kind: term.KeyRune, Rune: 'l'},
		{Kind: term.KeyRune, Rune: 'w'},
		{Kind: term.KeyRune, Rune: 'n'},
	} {
		p.focusedLink = 0
		p.handleKey(ev, 11)
		if p.focusedLink != -1 {
			t.Errorf("expected key %+v to clear focusedLink, got %d", ev, p.focusedLink)
		}
	}

	// Filter mode still skips fenced code block links.
	p.filterQuery = "fenced"
	p.rebuildFilter()
	frame.Reset()
	if err := p.RenderFrame(&frame, 100, 12); err != nil {
		t.Fatal(err)
	}
	if len(p.visibleLinks) != 0 {
		t.Errorf("expected fenced link to stay ignored under filter mode, got %+v", p.visibleLinks)
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyShiftTab}, 11)
	if p.statusMsg != "no links visible" {
		t.Errorf("expected Shift-Tab with 0 links to report 'no links visible', got %q", p.statusMsg)
	}
}

func TestWrappedLinkMouseRowMapping(t *testing.T) {
	// Long prefix pushes [Guide](guide.md) onto wrapped visual row 1 at width 24.
	src := "01234567890123456789 [Guide](guide.md)\n"
	buf := buffer.FromBytes("wrap.md", []byte(src))
	cfg := config.Default()
	cfg.NoColor = true
	cfg.LineNumbers = false
	cfg.Wrap = true
	p := New(buf, markdown.New(), cfg, Options{})

	var frame bytes.Buffer
	if err := p.RenderFrame(&frame, 24, 6); err != nil {
		t.Fatal(err)
	}
	if _, done := p.handleKey(term.KeyEvent{Kind: term.KeyMouseClick, MouseY: 0}, 5); done {
		t.Error("did not expect mouse click on visual row 0 to follow link")
	}
	res, done := p.handleKey(term.KeyEvent{Kind: term.KeyMouseClick, MouseY: 1}, 5)
	if !done || res.Action != ActionFollowLink || res.Link.Target != "guide.md" {
		t.Errorf("expected mouse click on wrapped visual row 1 to follow guide.md, got res=%+v done=%v", res, done)
	}
}

func TestAutoTransformRespectsMaxTransformBytes(t *testing.T) {
	cfg := config.Default()
	// Positive: small CSV auto-transforms into a Unicode table on open.
	small := buffer.FromBytes("small.csv", []byte("a,b\n1,2\n"))
	pSmall := New(small, csv.New(), cfg, Options{})
	if !pSmall.transformed || !strings.Contains(string(pSmall.buf.Line(0)), "┌") {
		t.Fatalf("expected small CSV to auto-transform, transformed=%v", pSmall.transformed)
	}

	// Negative: >16 MiB CSV must skip auto-transform on open AND refuse manual toggle safely.
	oversize := make([]byte, guard.MaxTransformBytes+16)
	for i := range oversize {
		oversize[i] = 'a'
	}
	oversize[10] = '\n'
	big := buffer.FromBytes("huge.csv", oversize)
	pBig := New(big, csv.New(), cfg, Options{})
	if pBig.transformed {
		t.Fatal("expected >16 MiB CSV to skip auto-transform in interactive pager")
	}
	pBig.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 't'}, 20)
	if pBig.transformed || !strings.Contains(pBig.statusMsg, "exceeds 16 MiB limit") {
		t.Errorf("expected manual transform cap message, got transformed=%v msg=%q", pBig.transformed, pBig.statusMsg)
	}
}

func TestHorizontalScrollInBrowseModeAndLayeredEsc(t *testing.T) {
	buf := buffer.FromBytes("wide.txt", []byte("0123456789abcdefghijklmnopqrstuvwxyz\nmatch line\n"))
	cfg := config.Default()
	cfg.Browse = true
	cfg.NoColor = true
	p := New(buf, markdown.New(), cfg, Options{FileBadge: "(1/2)"})

	// 'L' scrolls horizontally right even when Browse Mode is active; Left scrolls back before stepping siblings.
	if _, done := p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'L'}, 10); done || p.horizCol != 8 {
		t.Fatalf("expected L to scroll horizCol=8 in Browse Mode, got done=%v col=%d", done, p.horizCol)
	}
	var frame bytes.Buffer
	_ = p.RenderFrame(&frame, 80, 6)
	if !strings.Contains(frame.String(), "[col+8]") || !strings.Contains(frame.String(), "(1/2)") {
		t.Errorf("expected [col+8] and (1/2) in status bar, got %q", frame.String())
	}
	if _, done := p.handleKey(term.KeyEvent{Kind: term.KeyLeft}, 10); done || p.horizCol != 4 {
		t.Errorf("expected Left at col 8 to scroll to col 4 instead of sibling, got done=%v col=%d", done, p.horizCol)
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyRune, Rune: 'H'}, 10)
	if p.horizCol != 0 {
		t.Errorf("expected H to clamp horizCol to 0, got %d", p.horizCol)
	}

	// Layered Esc: filter cleared first, then search cleared.
	p.searchQuery = "match"
	p.rebuildMatches()
	p.filterQuery = "match"
	p.rebuildFilter()
	p.handleKey(term.KeyEvent{Kind: term.KeyEsc}, 10)
	if p.filterQuery != "" || p.searchQuery != "match" || p.statusMsg != "filter cleared" {
		t.Errorf("expected 1st Esc to clear filter only, filter=%q search=%q msg=%q", p.filterQuery, p.searchQuery, p.statusMsg)
	}
	p.handleKey(term.KeyEvent{Kind: term.KeyEsc}, 10)
	if p.searchQuery != "" || p.statusMsg != "search cleared" {
		t.Errorf("expected 2nd Esc to clear search, search=%q msg=%q", p.searchQuery, p.statusMsg)
	}
}

type errAfterChunkReader struct {
	sent bool
}

func (r *errAfterChunkReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, "first line\n"), nil
	}
	return 0, io.ErrUnexpectedEOF
}

func TestAsyncStreamErrSurfacedAndRenderRangeWrap(t *testing.T) {
	buf := buffer.FromReaderAsync("stdin", &errAfterChunkReader{})
	deadline := time.Now().Add(time.Second)
	for !buf.Done() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if buf.Err() == nil {
		t.Fatal("expected non-nil buffer.Err() from failing reader")
	}
	cfg := config.Default()
	cfg.NoColor = true
	p := New(buf, lang.Plain{}, cfg, Options{})
	var frame bytes.Buffer
	_ = p.RenderFrame(&frame, 80, 6)
	if !strings.Contains(frame.String(), "stream error:") {
		t.Errorf("expected stream error in status bar, got %q", frame.String())
	}

	// RenderRange with cfg.Wrap = true wraps lines cleanly.
	wrapCfg := config.Default()
	wrapCfg.NoColor = true
	wrapCfg.Wrap = true
	longBuf := buffer.FromBytes("doc.txt", []byte(strings.Repeat("word ", 25)+"\n"))
	var out bytes.Buffer
	if err := RenderRange(&out, longBuf, lang.Plain{}, wrapCfg, 1, 1); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "\n") < 2 {
		t.Errorf("expected wrapped output to span >=2 lines, got:\n%s", out.String())
	}
}

func TestSmartcaseHasMatchAndFindMatches(t *testing.T) {
	line := []byte("Error loading Café config: ERROR 42")
	if !hasMatch(line, "error") || len(findMatches(line, "error")) != 2 {
		t.Error("expected lowercase ASCII query to match case-insensitively twice")
	}
	if !hasMatch(line, "ERROR") || len(findMatches(line, "ERROR")) != 1 {
		t.Error("expected uppercase query to match case-sensitively once")
	}
	if !hasMatch(line, "café") || len(findMatches(line, "café")) != 1 {
		t.Error("expected Unicode lowercase query to match Café")
	}
	if hasMatch(line, "missing") || hasMatch(line, "") {
		t.Error("expected negative match on absent or empty query")
	}
}

func BenchmarkPagerRenderFrame(b *testing.B) {
	var sb strings.Builder
	for range 200 {
		sb.WriteString(`func (p *Pager) RenderFrame(out io.Writer, w, h int) error { return nil } // hot path` + "\n")
	}
	buf := buffer.FromBytes("pager.go", []byte(sb.String()))
	p := New(buf, golang.New(), config.Default(), Options{})
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		_ = p.RenderFrame(io.Discard, 100, 30)
	}
}

func BenchmarkPagerSmartcaseSearch(b *testing.B) {
	lines := make([][]byte, 1000)
	for i := range lines {
		lines[i] = []byte("2026-12-26T06:00:00Z INFO request handled latency_ms=12 status=200 path=/api/v1/items")
	}
	lines[777] = []byte("2026-12-26T06:00:01Z ERROR upstream timeout after 5000ms")
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		found := 0
		for _, ln := range lines {
			if hasMatch(ln, "timeout") {
				found++
			}
		}
		if found != 1 {
			b.Fatal(found)
		}
	}
}
