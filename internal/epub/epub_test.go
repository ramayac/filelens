package epub

import (
	"archive/zip"
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"
)

func buildSyntheticEPUB(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	// 1. Uncompressed mimetype first entry (standard EPUB spec)
	mh := &zip.FileHeader{Name: "mimetype", Method: zip.Store}
	mw, err := zw.CreateHeader(mh)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = mw.Write([]byte("application/epub+zip"))

	// 2. META-INF/container.xml
	cw, _ := zw.Create("META-INF/container.xml")
	_, _ = cw.Write([]byte(`<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>`))

	// 3. OEBPS/content.opf
	ow, _ := zw.Create("OEBPS/content.opf")
	_, _ = ow.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>Terminal Handbook</dc:title>
    <dc:creator>Ada Lovelace</dc:creator>
    <dc:language>en</dc:language>
    <dc:publisher>FileLens Press</dc:publisher>
    <dc:date>2026-12-06</dc:date>
    <dc:description>A compact guide to terminal tools.</dc:description>
    <meta name="cover" content="cover-img"/>
  </metadata>
  <manifest>
    <item id="ch1" href="ch1.xhtml" media-type="application/xhtml+xml"/>
    <item id="ch2" href="ch2.xhtml" media-type="application/xhtml+xml"/>
    <item id="cover-img" href="cover.png" media-type="image/png" properties="cover-image"/>
  </manifest>
  <spine>
    <itemref idref="ch1"/>
    <itemref idref="ch2"/>
  </spine>
</package>`))

	// 4. Chapters
	c1, _ := zw.Create("OEBPS/ch1.xhtml")
	_, _ = c1.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<html><head><title>Chapter One</title><style>body{color:red}</style></head>
<body>
<h1>Chapter One</h1>
<p>Welcome to <strong>FileLens</strong> and <em>EPUB</em> reading.</p>
<blockquote><p>Keep tools simple.</p></blockquote>
<ul><li>Fast</li><li>Read-only</li></ul>
</body></html>`))

	c2, _ := zw.Create("OEBPS/ch2.xhtml")
	_, _ = c2.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<html><body>
<h2>Second Part</h2>
<p>Run <code>fl book.epub</code> to read.</p>
<pre>fl --wrap book.epub</pre>
</body></html>`))

	// 5. Cover PNG
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 8, 8)))
	cov, _ := zw.Create("OEBPS/cover.png")
	_, _ = cov.Write(pngBuf.Bytes())

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSniffParseAndRenderEPUB(t *testing.T) {
	raw := buildSyntheticEPUB(t)
	if !Sniff("handbook.epub", raw) {
		t.Fatal("expected Sniff=true for EPUB")
	}
	if Sniff("notes.txt", []byte("plain text")) {
		t.Fatal("expected Sniff=false for plain text")
	}

	book, err := Parse("handbook.epub", raw)
	if err != nil {
		t.Fatalf("Parse EPUB: %v", err)
	}
	if book.Title != "Terminal Handbook" || book.Author != "Ada Lovelace" || book.Language != "en" {
		t.Errorf("unexpected EPUB metadata: %+v", book)
	}
	if len(book.Chapters) != 2 {
		t.Fatalf("expected 2 chapters, got %d", len(book.Chapters))
	}
	if book.CoverMIME != "image/png" || len(book.CoverData) == 0 {
		t.Errorf("expected PNG cover art, got mime=%q len=%d", book.CoverMIME, len(book.CoverData))
	}

	md := string(RenderMarkdown(book))
	for _, want := range []string{
		"# Terminal Handbook",
		"**Author:** Ada Lovelace",
		"## Table of Contents",
		"1. Chapter One",
		"2. Second Part",
		"**FileLens**",
		"*EPUB*",
		"> Keep tools simple.",
		"- Fast",
		"`fl book.epub`",
		"fl --wrap book.epub",
		"Press `v` to view cover art",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("rendered EPUB missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "color:red") {
		t.Errorf("style block should be stripped from rendered EPUB:\n%s", md)
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte("PK\x03\x04not a real epub"))
	f.Add([]byte(""))
	f.Fuzz(func(t *testing.T, data []byte) {
		book, err := ParseReaderAt("fuzz.epub", bytes.NewReader(data), int64(len(data)), true)
		if err == nil && book != nil {
			_ = RenderMarkdown(book)
		}
	})
}
