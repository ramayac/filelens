// Package epub implements a pure-Go, read-only EPUB parser and Markdown renderer
// using only Go's standard library (archive/zip + encoding/xml).
package epub

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"path/filepath"
	"strings"
)

const (
	maxEPUBChapters  = 500
	maxChapterBytes  = 4 * 1024 * 1024  // 4 MiB per chapter XHTML
	maxEPUBTextBytes = 32 * 1024 * 1024 // 32 MiB total rendered text
	maxCoverBytes    = 16 * 1024 * 1024 // 16 MiB cover art cap
)

// Chapter holds one rendered spine document from an EPUB book.
type Chapter struct {
	Title string
	Body  string
}

// Book holds parsed EPUB metadata, ordered chapters, and optional cover art.
type Book struct {
	Name        string
	Title       string
	Author      string
	Language    string
	Publisher   string
	Date        string
	Description string
	Tags        map[string]string
	Chapters    []Chapter
	CoverData   []byte
	CoverMIME   string
	Truncated   bool
}

// Sniff reports whether head/filename looks like an EPUB archive.
// Must be checked before generic ZIP sniffing because EPUB files are ZIP archives.
func Sniff(filename string, head []byte) bool {
	if len(head) < 4 || head[0] != 'P' || head[1] != 'K' || head[2] != 0x03 || head[3] != 0x04 {
		return false
	}
	checkLen := min(len(head), 128)
	if bytes.Contains(head[:checkLen], []byte("application/epub+zip")) {
		return true
	}
	return strings.EqualFold(filepath.Ext(filename), ".epub")
}

// Parse extracts OPF metadata, optional cover art, and ordered spine chapters from raw EPUB bytes.
func Parse(name string, data []byte) (*Book, error) {
	return ParseReaderAt(name, bytes.NewReader(data), int64(len(data)), true)
}

// ParseReaderAt reads an EPUB from an io.ReaderAt (such as an *os.File on disk without loading
// the full archive into RAM). When includeChapters is false, only OPF metadata, cover size, and
// spine chapter count are extracted for fast -m/--json inspection.
func ParseReaderAt(name string, r io.ReaderAt, size int64, includeChapters bool) (*Book, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("open epub zip: %w", err)
	}

	files := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		clean := strings.TrimPrefix(path.Clean(f.Name), "/")
		files[clean] = f
	}

	opfPath := findOPFPath(files)
	if opfPath == "" {
		return nil, errors.New("epub OPF package not found")
	}
	opfFile, ok := files[opfPath]
	if !ok {
		return nil, fmt.Errorf("epub OPF entry missing: %s", opfPath)
	}
	opfBytes, err := readZipBounded(opfFile, maxChapterBytes)
	if err != nil {
		return nil, fmt.Errorf("read epub OPF: %w", err)
	}

	pkg, err := parseOPF(opfBytes)
	if err != nil {
		return nil, fmt.Errorf("parse epub OPF: %w", err)
	}

	book := &Book{
		Name:        name,
		Title:       pkg.title,
		Author:      pkg.author,
		Language:    pkg.language,
		Publisher:   pkg.publisher,
		Date:        pkg.date,
		Description: pkg.description,
		Tags:        make(map[string]string),
	}
	setTag := func(k, v string) {
		if v != "" {
			book.Tags[k] = v
		}
	}
	setTag("Title", book.Title)
	setTag("Author", book.Author)
	setTag("Language", book.Language)
	setTag("Publisher", book.Publisher)
	setTag("Date", book.Date)

	opfDir := path.Dir(opfPath)
	if opfDir == "." {
		opfDir = ""
	}
	resolveHref := func(href string) string {
		if unesc, err := url.PathUnescape(href); err == nil {
			href = unesc
		}
		if idx := strings.IndexByte(href, '#'); idx >= 0 {
			href = href[:idx]
		}
		if opfDir != "" {
			return strings.TrimPrefix(path.Clean(path.Join(opfDir, href)), "/")
		}
		return strings.TrimPrefix(path.Clean(href), "/")
	}

	// Extract cover art if present in manifest.
	if coverItem, ok := findCoverItem(pkg); ok {
		if cf, ok := files[resolveHref(coverItem.href)]; ok {
			if raw, err := readZipBounded(cf, maxCoverBytes); err == nil && len(raw) > 0 {
				book.CoverData = raw
				book.CoverMIME = coverItem.mediaType
			}
		}
	}

	if !includeChapters {
		for _, idref := range pkg.spine {
			if item, ok := pkg.manifest[idref]; ok {
				if _, ok := files[resolveHref(item.href)]; ok {
					book.Chapters = append(book.Chapters, Chapter{Title: item.id})
				}
			}
		}
		return book, nil
	}

	// Extract chapters in spine order.
	totalText := 0
	for i, idref := range pkg.spine {
		if i >= maxEPUBChapters || totalText >= maxEPUBTextBytes {
			book.Truncated = true
			break
		}
		item, ok := pkg.manifest[idref]
		if !ok {
			continue
		}
		cf, ok := files[resolveHref(item.href)]
		if !ok {
			continue
		}
		raw, err := readZipBounded(cf, maxChapterBytes)
		if err != nil {
			continue
		}
		title, body := xhtmlToMarkdown(raw)
		if body == "" {
			continue
		}
		if title == "" {
			title = strings.TrimSuffix(path.Base(item.href), path.Ext(item.href))
		}
		totalText += len(body)
		book.Chapters = append(book.Chapters, Chapter{Title: title, Body: body})
	}

	return book, nil
}

// RenderMarkdown formats a parsed EPUB book into clean Markdown for the pager and --cat mode.
func RenderMarkdown(b *Book) []byte {
	var out bytes.Buffer
	title := b.Title
	if title == "" {
		title = filepath.Base(b.Name)
	}
	fmt.Fprintf(&out, "# %s\n\n", title)
	if b.Author != "" {
		fmt.Fprintf(&out, "**Author:** %s  \n", b.Author)
	}
	if b.Publisher != "" {
		fmt.Fprintf(&out, "**Publisher:** %s  \n", b.Publisher)
	}
	if b.Language != "" {
		fmt.Fprintf(&out, "**Language:** %s  \n", b.Language)
	}
	if b.Date != "" {
		fmt.Fprintf(&out, "**Date:** %s  \n", b.Date)
	}
	fmt.Fprintf(&out, "**Chapters:** %d", len(b.Chapters))
	if len(b.CoverData) > 0 {
		out.WriteString("  |  Press `v` to view cover art")
	}
	out.WriteString("\n\n")

	if b.Description != "" {
		fmt.Fprintf(&out, "> %s\n\n", strings.ReplaceAll(b.Description, "\n", "\n> "))
	}

	if len(b.Chapters) > 1 {
		out.WriteString("## Table of Contents\n\n")
		for i, ch := range b.Chapters {
			fmt.Fprintf(&out, "%d. %s\n", i+1, ch.Title)
		}
		out.WriteByte('\n')
	}

	for i, ch := range b.Chapters {
		fmt.Fprintf(&out, "── Chapter %d / %d: %s ──────────────────────────────────\n\n", i+1, len(b.Chapters), ch.Title)
		out.WriteString(ch.Body)
		out.WriteString("\n\n")
	}
	if len(b.Chapters) == 0 {
		out.WriteString("(no readable text chapters found in this EPUB)\n")
	}
	if b.Truncated {
		fmt.Fprintf(&out, "... truncated after %d chapters ...\n", len(b.Chapters))
	}
	return out.Bytes()
}

type opfItem struct {
	id         string
	href       string
	mediaType  string
	properties string
}

type opfPackage struct {
	title       string
	author      string
	language    string
	publisher   string
	date        string
	description string
	coverID     string
	manifest    map[string]opfItem
	spine       []string
}

func findOPFPath(files map[string]*zip.File) string {
	if cf, ok := files["META-INF/container.xml"]; ok {
		if raw, err := readZipBounded(cf, 256*1024); err == nil {
			dec := xml.NewDecoder(bytes.NewReader(raw))
			dec.Strict = false
			for {
				tok, err := dec.Token()
				if err != nil {
					break
				}
				if se, ok := tok.(xml.StartElement); ok && strings.EqualFold(se.Name.Local, "rootfile") {
					for _, attr := range se.Attr {
						if strings.EqualFold(attr.Name.Local, "full-path") && attr.Value != "" {
							return strings.TrimPrefix(path.Clean(attr.Value), "/")
						}
					}
				}
			}
		}
	}
	for name := range files {
		if strings.HasSuffix(strings.ToLower(name), ".opf") {
			return name
		}
	}
	return ""
}

func parseOPF(raw []byte) (*opfPackage, error) {
	pkg := &opfPackage{
		manifest: make(map[string]opfItem),
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity

	var curMeta string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return pkg, nil
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			switch local {
			case "title", "creator", "language", "publisher", "date", "description":
				curMeta = local
			case "meta":
				var nameAttr, contentAttr string
				for _, a := range t.Attr {
					switch strings.ToLower(a.Name.Local) {
					case "name":
						nameAttr = strings.ToLower(strings.TrimSpace(a.Value))
					case "content":
						contentAttr = strings.TrimSpace(a.Value)
					}
				}
				if nameAttr == "cover" && contentAttr != "" {
					pkg.coverID = contentAttr
				}
			case "item":
				var it opfItem
				for _, a := range t.Attr {
					switch strings.ToLower(a.Name.Local) {
					case "id":
						it.id = a.Value
					case "href":
						it.href = a.Value
					case "media-type":
						it.mediaType = a.Value
					case "properties":
						it.properties = a.Value
					}
				}
				if it.id != "" && it.href != "" {
					pkg.manifest[it.id] = it
				}
			case "itemref":
				for _, a := range t.Attr {
					if strings.ToLower(a.Name.Local) == "idref" && a.Value != "" {
						pkg.spine = append(pkg.spine, a.Value)
					}
				}
			}
		case xml.EndElement:
			if strings.ToLower(t.Name.Local) == curMeta {
				curMeta = ""
			}
		case xml.CharData:
			if curMeta == "" {
				continue
			}
			val := strings.TrimSpace(string(t))
			if val == "" {
				continue
			}
			switch curMeta {
			case "title":
				if pkg.title == "" {
					pkg.title = val
				}
			case "creator":
				if pkg.author == "" {
					pkg.author = val
				}
			case "language":
				if pkg.language == "" {
					pkg.language = val
				}
			case "publisher":
				if pkg.publisher == "" {
					pkg.publisher = val
				}
			case "date":
				if pkg.date == "" {
					pkg.date = val
				}
			case "description":
				if pkg.description == "" {
					pkg.description = val
				}
			}
		}
	}
	return pkg, nil
}

func findCoverItem(pkg *opfPackage) (opfItem, bool) {
	if pkg.coverID != "" {
		if it, ok := pkg.manifest[pkg.coverID]; ok && strings.HasPrefix(it.mediaType, "image/") {
			return it, true
		}
	}
	for _, it := range pkg.manifest {
		if strings.Contains(it.properties, "cover-image") && strings.HasPrefix(it.mediaType, "image/") {
			return it, true
		}
	}
	for _, it := range pkg.manifest {
		if strings.HasPrefix(it.mediaType, "image/") &&
			(strings.Contains(strings.ToLower(it.id), "cover") || strings.Contains(strings.ToLower(it.href), "cover")) {
			return it, true
		}
	}
	return opfItem{}, false
}

func readZipBounded(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	return io.ReadAll(io.LimitReader(rc, limit))
}

// xhtmlToMarkdown converts an EPUB XHTML chapter into readable Markdown text.
func xhtmlToMarkdown(raw []byte) (title string, body string) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = false
	dec.AutoClose = xml.HTMLAutoClose
	dec.Entity = xml.HTMLEntity

	var out strings.Builder
	skipDepth := 0
	inTitle := false
	inPre := false
	inHeading := 0
	inQuote := false
	var headingBuf strings.Builder

	ensureBlankLine := func() {
		s := out.String()
		if s == "" {
			return
		}
		if !strings.HasSuffix(s, "\n\n") {
			if strings.HasSuffix(s, "\n") {
				out.WriteByte('\n')
			} else {
				out.WriteString("\n\n")
			}
		}
	}

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			tag := strings.ToLower(t.Name.Local)
			switch tag {
			case "script", "style", "svg":
				skipDepth++
				continue
			case "title":
				inTitle = true
				continue
			}
			if skipDepth > 0 {
				continue
			}
			switch tag {
			case "h1", "h2", "h3", "h4", "h5", "h6":
				ensureBlankLine()
				level := int(tag[1] - '0')
				inHeading = level
				headingBuf.Reset()
				out.WriteString(strings.Repeat("#", level) + " ")
			case "p", "div", "section", "article":
				ensureBlankLine()
				if inQuote {
					out.WriteString("> ")
				}
			case "br":
				out.WriteByte('\n')
				if inQuote {
					out.WriteString("> ")
				}
			case "hr":
				ensureBlankLine()
				out.WriteString("---\n\n")
			case "li":
				if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
					out.WriteByte('\n')
				}
				out.WriteString("- ")
			case "blockquote":
				ensureBlankLine()
				inQuote = true
				out.WriteString("> ")
			case "pre":
				ensureBlankLine()
				inPre = true
				out.WriteString("```\n")
			case "code":
				if !inPre {
					out.WriteByte('`')
				}
			case "strong", "b":
				out.WriteString("**")
			case "em", "i":
				out.WriteByte('*')
			}

		case xml.EndElement:
			tag := strings.ToLower(t.Name.Local)
			switch tag {
			case "script", "style", "svg":
				if skipDepth > 0 {
					skipDepth--
				}
				continue
			case "title":
				inTitle = false
				continue
			}
			if skipDepth > 0 {
				continue
			}
			switch tag {
			case "h1", "h2", "h3", "h4", "h5", "h6":
				if title == "" && inHeading <= 2 {
					if h := strings.TrimSpace(headingBuf.String()); h != "" {
						title = h
					}
				}
				inHeading = 0
				out.WriteString("\n\n")
			case "p", "div", "section", "article":
				ensureBlankLine()
			case "li":
				out.WriteByte('\n')
			case "blockquote":
				inQuote = false
				ensureBlankLine()
			case "pre":
				inPre = false
				if !strings.HasSuffix(out.String(), "\n") {
					out.WriteByte('\n')
				}
				out.WriteString("```\n\n")
			case "code":
				if !inPre {
					out.WriteByte('`')
				}
			case "strong", "b":
				out.WriteString("**")
			case "em", "i":
				out.WriteByte('*')
			}

		case xml.CharData:
			if inTitle {
				if title == "" {
					if s := strings.TrimSpace(string(t)); s != "" {
						title = s
					}
				}
				continue
			}
			if skipDepth > 0 {
				continue
			}
			if inPre {
				out.WriteString(string(t))
				continue
			}
			collapsed := collapseWhitespace(string(t))
			if collapsed == "" {
				continue
			}
			if collapsed == " " {
				s := out.String()
				if s == "" || strings.HasSuffix(s, " ") || strings.HasSuffix(s, "\n") {
					continue
				}
			}
			if inHeading > 0 {
				headingBuf.WriteString(collapsed)
			}
			out.WriteString(collapsed)
		}
	}

	return title, strings.TrimSpace(out.String())
}

func collapseWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inSpace := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
		} else {
			b.WriteRune(r)
			inSpace = false
		}
	}
	return b.String()
}
