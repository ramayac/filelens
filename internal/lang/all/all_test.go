package all

import (
	"strings"
	"testing"

	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/lang/csv"
	"github.com/ramayac/filelens/internal/lang/dockerfile"
	"github.com/ramayac/filelens/internal/lang/env"
	"github.com/ramayac/filelens/internal/lang/golang"
	"github.com/ramayac/filelens/internal/lang/html"
	"github.com/ramayac/filelens/internal/lang/json"
	"github.com/ramayac/filelens/internal/lang/letlang"
	"github.com/ramayac/filelens/internal/lang/m3u"
	"github.com/ramayac/filelens/internal/lang/makefile"
	"github.com/ramayac/filelens/internal/lang/markdown"
	"github.com/ramayac/filelens/internal/lang/nfo"
	"github.com/ramayac/filelens/internal/lang/srt"
)

func TestRegistryDetection(t *testing.T) {
	reg := DefaultRegistry()
	cases := map[string]string{
		"main.go":         "Go",
		"data.json":       "JSON",
		"README.md":       "Markdown",
		"index.html":      "HTML",
		"metrics.csv":     "CSV",
		"Makefile":        "Makefile",
		"rules.mk":        "Makefile",
		"Dockerfile":      "Dockerfile",
		"Dockerfile.prod": "Dockerfile",
		".dockerignore":   "Dockerfile",
		".env":            "Env/Properties",
		".env.production": "Env/Properties",
		"app.properties":  "Env/Properties",
		"album.m3u8":      "M3U Playlist",
		"movie.srt":       "SRT Subtitles",
		"release.nfo":     "NFO",
		"notes.let":       "LET",
		"notes.txt":       "Plain Text",
	}
	for file, want := range cases {
		got := reg.Detect(file, nil).Name()
		if got != want {
			t.Errorf("Detect(%q) = %q, want %q", file, got, want)
		}
	}
}

func TestGolangMultilineAndImports(t *testing.T) {
	g := golang.New()
	spans, st := g.LexLine([]byte("/* start comment"), 0, nil)
	if len(spans) != 1 || spans[0].Kind != lang.TkComment || st == 0 {
		t.Fatalf("expected block comment state, got spans=%v st=%d", spans, st)
	}
	spans, st = g.LexLine([]byte("end */ func main()"), st, nil)
	if st != 0 || len(spans) < 2 || spans[0].Kind != lang.TkComment || spans[1].Kind != lang.TkKeyword {
		t.Fatalf("expected comment close + func keyword, got spans=%v st=%d", spans, st)
	}

	links := g.FindLinks([]byte("\t\"github.com/ramayac/filelens/internal/config\""), 5)
	if len(links) != 1 || links[0].Target != "go:github.com/ramayac/filelens/internal/config" {
		t.Errorf("unexpected Go import links: %+v", links)
	}
}

func TestJSONPrettyPrint(t *testing.T) {
	j := json.New()
	spans, _ := j.LexLine([]byte(`{"name": "fl", "fast": true, "n": 42}`), 0, nil)
	hasKey, hasStr, hasKw, hasNum := false, false, false, false
	for _, s := range spans {
		switch s.Kind {
		case lang.TkKey:
			hasKey = true
		case lang.TkString:
			hasStr = true
		case lang.TkKeyword:
			hasKw = true
		case lang.TkNumber:
			hasNum = true
		}
	}
	if !hasKey || !hasStr || !hasKw || !hasNum {
		t.Errorf("expected key/str/kw/num spans, got %+v", spans)
	}
	pretty, err := j.Transform([]byte(`{"a":1,"b":[2,3]}`))
	if err != nil || !strings.Contains(string(pretty), "\n  \"a\": 1") {
		t.Errorf("unexpected pretty JSON: %q (err=%v)", pretty, err)
	}
}

func TestMarkdownFenceAndLinks(t *testing.T) {
	m := markdown.New()
	_, st := m.LexLine([]byte("```go"), 0, nil)
	if st == 0 {
		t.Fatal("expected fence state")
	}
	spans, st := m.LexLine([]byte("fmt.Println(1)"), st, nil)
	if st == 0 || len(spans) != 1 || spans[0].Kind != lang.TkString {
		t.Fatalf("expected code block span, got %v st=%d", spans, st)
	}
	_, st = m.LexLine([]byte("```"), st, nil)
	if st != 0 {
		t.Fatal("expected fence close")
	}

	links := m.FindLinks([]byte("See [Guide](docs/guide.md#intro) and [Web](https://example.com)"), 3)
	if len(links) != 2 {
		t.Fatalf("expected 2 links, got %+v", links)
	}
	if links[0].Target != "docs/guide.md#intro" || links[0].External {
		t.Errorf("unexpected local link: %+v", links[0])
	}
	if !links[1].External {
		t.Errorf("expected external link: %+v", links[1])
	}
}

func TestHTMLLinksAndComments(t *testing.T) {
	h := html.New()
	_, st := h.LexLine([]byte("<!-- multi"), 0, nil)
	if st == 0 {
		t.Fatal("expected HTML comment state")
	}
	_, st = h.LexLine([]byte("line --> <a href=\"next.html\">Next</a>"), st, nil)
	if st != 0 {
		t.Fatal("expected HTML comment close")
	}
	links := h.FindLinks([]byte(`<a href="other.html">Go</a><img src="pic.png">`), 1)
	if len(links) != 2 || links[0].Target != "other.html" || links[1].Target != "pic.png" {
		t.Errorf("unexpected HTML links: %+v", links)
	}
}

func TestCSVTableTransform(t *testing.T) {
	c := csv.New()
	spans, _ := c.LexLine([]byte(`"a,b",123,true`), 0, nil)
	if len(spans) < 5 {
		t.Fatalf("expected rainbow column spans, got %+v", spans)
	}
	out, err := c.Transform([]byte("name,val\nalice 🚀,1\nbob,200\n"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, "┌") || !strings.Contains(s, "├") || !strings.Contains(s, "└") || !strings.Contains(s, "│ alice 🚀 │ 1   │") {
		t.Errorf("unexpected aligned Unicode CSV table:\n%s", s)
	}
}

func TestMakefileDockerfileEnv(t *testing.T) {
	mk := makefile.New()
	spans, _ := mk.LexLine([]byte("build: $(SRC)"), 0, nil)
	if len(spans) < 3 || spans[0].Kind != lang.TkHeading {
		t.Errorf("unexpected makefile spans: %+v", spans)
	}

	df := dockerfile.New()
	spans, st := df.LexLine([]byte("FROM --platform=$BUILDPLATFORM golang:1.24 AS builder \\"), 0, nil)
	if st != 1 || len(spans) < 3 || spans[0].Kind != lang.TkKeyword {
		t.Errorf("unexpected dockerfile spans=%+v st=%d", spans, st)
	}

	e := env.New()
	masked, err := e.Transform([]byte("APP_ENV=prod\nAPI_SECRET=supersecret123\nDB_PASSWORD=hunter2\n"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(masked)
	if !strings.Contains(s, "APP_ENV=prod") || strings.Contains(s, "supersecret123") || strings.Contains(s, "hunter2") {
		t.Errorf("unexpected env masking: %q", s)
	}
}

func TestM3USRTNFOAndLET(t *testing.T) {
	pl := m3u.New()
	spans, _ := pl.LexLine([]byte("#EXTINF:215,Daft Punk - Voyager"), 0, nil)
	if len(spans) < 3 || spans[0].Kind != lang.TkDirective {
		t.Errorf("unexpected m3u spans: %+v", spans)
	}
	links := pl.FindLinks([]byte("01 - Voyager.flac"), 2)
	if len(links) != 1 || links[0].Target != "01 - Voyager.flac" || links[0].External {
		t.Errorf("unexpected m3u link: %+v", links)
	}

	sub := srt.New()
	spans, _ = sub.LexLine([]byte("00:01:23,450 --> 00:01:26,000"), 0, nil)
	if len(spans) != 3 || spans[1].Kind != lang.TkOperator {
		t.Errorf("unexpected srt timestamp spans: %+v", spans)
	}

	nf := nfo.New()
	// CP437 0xDB is '█' (full block)
	decoded := string(nfo.DecodeCP437([]byte{0xdb, ' ', 'A'}))
	if decoded != "█ A" {
		t.Errorf("CP437 decode got %q, want %q", decoded, "█ A")
	}
	spans, _ = nf.LexLine([]byte("Release Date : 2026-12-04"), 0, nil)
	if len(spans) < 2 || spans[0].Kind != lang.TkKey {
		t.Errorf("unexpected nfo spans: %+v", spans)
	}

	lt := letlang.New()
	spans, _ = lt.LexLine([]byte("[00:15.20] Hello world"), 0, nil)
	if len(spans) < 2 || spans[0].Kind != lang.TkDirective {
		t.Errorf("unexpected let spans: %+v", spans)
	}
}

func TestCheckpointCache(t *testing.T) {
	g := golang.New()
	cache := lang.NewCache(g)
	lines := make([][]byte, 1200)
	for i := range lines {
		lines[i] = []byte("var x = 1")
	}
	lines[10] = []byte("/* open block")
	lines[1100] = []byte("close */")

	if st := cache.StateAt(1050, func(i int) []byte { return lines[i] }); st == 0 {
		t.Error("expected block comment state at line 1050")
	}
	if st := cache.StateAt(1105, func(i int) []byte { return lines[i] }); st != 0 {
		t.Error("expected normal state after line 1100")
	}
}

func TestTransformersAndExtraLexers(t *testing.T) {
	// Env lexer + ToggleKey/ToggleLabel
	ev := env.New()
	if ev.ToggleKey() != 'S' || ev.ToggleLabel() == "" {
		t.Errorf("unexpected env toggle: %q %q", ev.ToggleKey(), ev.ToggleLabel())
	}
	spans, _ := ev.LexLine([]byte("# comment\n"), 0, nil)
	if len(spans) == 0 || spans[0].Kind != lang.TkComment {
		t.Errorf("expected env comment span, got %+v", spans)
	}
	spans, _ = ev.LexLine([]byte(`API_KEY="secret"`), 0, nil)
	if len(spans) < 2 || spans[0].Kind != lang.TkKey {
		t.Errorf("expected env key/val spans, got %+v", spans)
	}

	// CSV table row lexer + ToggleKey/ToggleLabel
	c := csv.New()
	if c.ToggleKey() != 't' || c.ToggleLabel() == "" {
		t.Errorf("unexpected csv toggle: %q %q", c.ToggleKey(), c.ToggleLabel())
	}
	spans, _ = c.LexLine([]byte("┌──────┬─────┐"), 0, nil)
	if len(spans) == 0 {
		t.Error("expected spans for CSV border row")
	}
	spans, _ = c.LexLine([]byte("│ item │ qty │"), 0, nil)
	if len(spans) < 2 {
		t.Errorf("expected spans for CSV table row, got %+v", spans)
	}

	// NFO Transform (CP437 decode) + art-line detection + ToggleKey/ToggleLabel
	nf := nfo.New()
	if nf.ToggleKey() != 'c' || nf.ToggleLabel() == "" {
		t.Errorf("unexpected nfo toggle: %q %q", nf.ToggleKey(), nf.ToggleLabel())
	}
	artOut, err := nf.Transform([]byte{0xdb, 0xdb, 0xdb, '\n'})
	if err != nil || !strings.Contains(string(artOut), "███") {
		t.Errorf("unexpected nfo transform: %q err=%v", artOut, err)
	}
	spans, _ = nf.LexLine([]byte("████████████"), 0, nil)
	if len(spans) == 0 {
		t.Error("expected nfo art-line span")
	}

	// JSON & Markdown ToggleLabel
	if json.New().ToggleLabel() == "" || markdown.New().ToggleLabel() == "" {
		t.Error("expected non-empty ToggleLabel for JSON and Markdown")
	}
}

func BenchmarkGolangLexLine(b *testing.B) {
	g := golang.New()
	line := []byte(`func (p *Pager) Render(w io.Writer, line int) error { return fmt.Errorf("err %d", line) } // fast`)
	var spans []lang.Span
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		spans, _ = g.LexLine(line, 0, spans[:0])
	}
}
