package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/ramayac/filelens/internal/archive"
	"github.com/ramayac/filelens/internal/audio"
	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/epub"
	"github.com/ramayac/filelens/internal/fsnav"
	"github.com/ramayac/filelens/internal/guard"
	"github.com/ramayac/filelens/internal/hex"
	imageview "github.com/ramayac/filelens/internal/image"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/meta"
	"github.com/ramayac/filelens/internal/nav"
	"github.com/ramayac/filelens/internal/pager"
	pdfview "github.com/ramayac/filelens/internal/pdf"
	"github.com/ramayac/filelens/internal/term"
	"github.com/ramayac/filelens/internal/torrent"
)

type loadedDoc struct {
	origBuf   *buffer.Buffer
	viewBuf   *buffer.Buffer
	language  lang.Language
	epubBook  *epub.Book
	pdfDoc    *pdfview.Document
	forceWrap bool
}

// runInteractive runs a single flat, non-recursive navigation loop across all file types
// and CLI file arguments, backed by nav.History.
func runInteractive(tty *term.TTY, files []string, cfg config.Config, reg *lang.Registry) error {
	var history nav.History
	fileIdx := 0
	curPath := files[0]
	startLine := 0
	anchor := ""
	statusMsg := ""
	multiFile := len(files) > 1

	popOrExit := func(cur string, line int) bool {
		if prev, ok := history.Back(nav.Frame{Path: cur, TopLine: line}); ok {
			curPath, startLine, anchor = prev.Path, prev.TopLine, ""
			return true
		}
		return false
	}

	stepCLIFile := func(delta int) bool {
		if !multiFile {
			return false
		}
		fileIdx = (fileIdx + delta + len(files)) % len(files)
		curPath, startLine, anchor = files[fileIdx], 0, ""
		return true
	}

	applyBrowse := func(act nav.BrowseAction) bool {
		switch act {
		case nav.BrowsePrevFile:
			return stepCLIFile(-1)
		case nav.BrowseNextFile:
			return stepCLIFile(+1)
		default:
			return handleBrowseAction(&curPath, &startLine, &anchor, act)
		}
	}

	finishBrowse := func(act nav.BrowseAction) bool {
		return applyBrowse(act) || popOrExit(curPath, 0)
	}

	prevPath := ""
	for {
		debugLog(cfg, "opening %s (line=%d anchor=%q browse=%v)", curPath, startLine, anchor, cfg.Browse)
		lastPath := prevPath
		prevPath = curPath

		// 0. Directory target -> read-only directory browser (auto-enables Browse Mode)
		if fi, err := os.Stat(curPath); err == nil && fi.IsDir() {
			cfg.Browse = true
			dRes, err := fsnav.RunDir(tty, curPath, dirCursorName(curPath, lastPath), cfg, func(p string) []string {
				return extractMetaLines(p, nil, reg)
			})
			if err != nil {
				return err
			}
			if dRes.Action == fsnav.DirOpenFile {
				curPath, startLine, anchor = dRes.Path, 0, ""
				continue
			}
			return nil
		}

		head, fi, err := buffer.ReadHead(curPath, 8192)
		if err != nil {
			return err
		}

		// 1. Zip or ISO 9660 archive (read-only inspector with in-memory drill-down)
		if listing, isArch, err := openArchiveDisk(curPath, head); isArch {
			if err != nil {
				return err
			}
			act, err := archive.Run(tty, listing, cfg, multiFile, func(entryName string, entryData []byte) error {
				return viewInMemory(tty, entryName, entryData, cfg, reg)
			})
			_ = listing.Close()
			if err != nil {
				return err
			}
			if finishBrowse(act) {
				continue
			}
			return nil
		}

		// 2. Audio (MP3 / FLAC tags + embedded cover art via io.ReaderAt)
		if _, ok := audio.SniffFormat(curPath, head); ok {
			info, err := parseAudioDisk(curPath, fi)
			if err != nil {
				return err
			}
			act, err := audio.Run(tty, info, cfg, multiFile)
			if err != nil {
				return err
			}
			if finishBrowse(act) {
				continue
			}
			return nil
		}

		// 3. Image (Kitty / TrueColor half-block + EXIF/chunk metadata toggle)
		if _, ok := imageview.SniffFormat(head); ok {
			raw, _, trunc, err := buffer.ReadFileBounded(curPath, buffer.MaxNonRegularBytes)
			if err != nil {
				return err
			}
			if trunc {
				return fmt.Errorf("%s: image exceeds %d MiB safety limit", curPath, buffer.MaxNonRegularBytes/(1024*1024))
			}
			act, err := imageview.Run(tty, curPath, raw, extractMetaLines(curPath, raw, reg), cfg, multiFile)
			if err != nil {
				return err
			}
			if finishBrowse(act) {
				continue
			}
			return nil
		}

		// 4. PDF, EPUB, BitTorrent (.torrent), Text, Code, Gzip, or Binary (hex dump)
		var origBuf, viewBuf *buffer.Buffer
		var language lang.Language = lang.Plain{}
		var pdfDoc *pdfview.Document
		var epubBook *epub.Book
		pagerCfg := cfg

		if doc, err := loadDocumentDisk(curPath, head, fi, cfg.Debug, reg); err == nil && doc != nil {
			origBuf = doc.origBuf
			viewBuf = doc.viewBuf
			language = doc.language
			pdfDoc = doc.pdfDoc
			epubBook = doc.epubBook
			if doc.forceWrap {
				pagerCfg.Wrap = true
			}
		} else {
			origBuf, err = buffer.OpenFile(curPath)
			if err != nil {
				return err
			}
			viewBuf, language = prepareTextOrHex(curPath, origBuf, reg)
		}

		if anchor != "" {
			startLine = nav.FindHeadingLine(viewBuf, anchor)
			anchor = ""
		}

		var sibBadge, fileBadge string
		if cfg.Browse {
			sibBadge = fsnav.SiblingBadge(curPath, false)
		}
		if multiFile && curPath == files[fileIdx] {
			fileBadge = fmt.Sprintf("(%d/%d)", fileIdx+1, len(files))
		}
		p := pager.New(viewBuf, language, pagerCfg, pager.Options{
			StartLine:     startLine,
			CanBack:       history.CanBack(),
			CanForward:    history.CanForward(),
			MultiFile:     multiFile,
			AllowVisual:   pdfDoc != nil || (epubBook != nil && len(epubBook.CoverData) > 0),
			SiblingBadge:  sibBadge,
			FileBadge:     fileBadge,
			InitialStatus: statusMsg,
		})
		statusMsg = ""
		res, err := p.Run(tty)
		_ = origBuf.Close()
		if err != nil {
			return err
		}

		switch res.Action {
		case pager.ActionFollowLink:
			target, status := nav.Resolve(curPath, res.Link)
			switch status {
			case nav.ResolveOK:
				history.Push(nav.Frame{Path: curPath, TopLine: res.TopLine})
				curPath, startLine, anchor = target.Path, 0, target.Anchor
			case nav.ResolveBlockedNonMD:
				if err := term.CopyOSC52(tty.Out(), res.Link.Target); err != nil {
					statusMsg = "copy failed: " + err.Error()
				} else {
					statusMsg = "copied non-md link: " + res.Link.Target
				}
				startLine = res.TopLine
			case nav.ResolveBlockedSymlink:
				debugLog(cfg, "blocked symlink link %q from %s", res.Link.Target, curPath)
				statusMsg = "link blocked (non-md symlink): " + res.Link.Target
				startLine = res.TopLine
			case nav.ResolveNotFound:
				debugLog(cfg, "unresolved link %q from %s", res.Link.Target, curPath)
				statusMsg = "link not found: " + res.Link.Target
				startLine = res.TopLine
			default:
				debugLog(cfg, "blocked link %q from %s", res.Link.Target, curPath)
				statusMsg = "cannot open link: " + res.Link.Target
				startLine = res.TopLine
			}
		case pager.ActionBack:
			if !popOrExit(curPath, res.TopLine) {
				return nil
			}
		case pager.ActionForward:
			if next, ok := history.Forward(nav.Frame{Path: curPath, TopLine: res.TopLine}); ok {
				curPath, startLine, anchor = next.Path, next.TopLine, ""
			} else {
				startLine = res.TopLine
			}
		case pager.ActionNextFile:
			stepCLIFile(+1)
		case pager.ActionPrevFile:
			stepCLIFile(-1)
		case pager.ActionPrevSibling:
			handleBrowseAction(&curPath, &startLine, &anchor, nav.BrowsePrevSibling)
		case pager.ActionNextSibling:
			handleBrowseAction(&curPath, &startLine, &anchor, nav.BrowseNextSibling)
		case pager.ActionOpenParentDir:
			handleBrowseAction(&curPath, &startLine, &anchor, nav.BrowseParentDir)
		case pager.ActionToggleVisual:
			if epubBook != nil && len(epubBook.CoverData) > 0 {
				covCfg := cfg
				covCfg.Browse = false
				_, _ = imageview.Run(tty, filepath.Base(curPath)+" [cover]", epubBook.CoverData, extractMetaLines(curPath, nil, reg), covCfg, false)
				startLine = res.TopLine
				continue
			}
			if pdfDoc != nil {
				if pdfview.VisualTool() == "" {
					statusMsg = "visual PDF requires pdftoppm (brew install poppler) or mutool"
					startLine = res.TopLine
					continue
				}
				vAct, err := pdfview.RunVisual(tty, curPath, pdfDoc, cfg, multiFile)
				if err != nil {
					debugLog(cfg, "visual PDF error: %v", err)
					statusMsg = "visual PDF error: " + err.Error()
					startLine = res.TopLine
					continue
				}
				if vAct == nav.BrowseSwitchToText {
					startLine = res.TopLine
				} else if !applyBrowse(vAct) {
					if !popOrExit(curPath, res.TopLine) {
						return nil
					}
				}
			}
		default:
			return nil
		}
	}
}

func extractMetaLines(path string, raw []byte, reg *lang.Registry) []string {
	if mi, err := meta.Extract(path, raw, reg); err == nil {
		return meta.FormatLines(mi)
	}
	return nil
}

func openArchiveDisk(path string, head []byte) (*archive.Listing, bool, error) {
	isEPUB := epub.Sniff(path, head)
	if archive.IsZip(head) && !isEPUB {
		l, err := archive.Open(path)
		return l, true, err
	}
	if archive.IsISOFile(path) {
		l, err := archive.OpenISO(path)
		return l, true, err
	}
	return nil, false, nil
}

func openArchiveBytes(name string, data []byte) (*archive.Listing, bool, error) {
	if archive.IsZip(data) && !epub.Sniff(name, data) {
		l, err := archive.FromBytes(name, data)
		return l, true, err
	}
	if archive.IsISOAt(bytes.NewReader(data)) {
		l, err := archive.FromISOBytes(name, data)
		return l, true, err
	}
	return nil, false, nil
}

func parseAudioDisk(path string, fi os.FileInfo) (*audio.Info, error) {
	if fi != nil && fi.Mode().IsRegular() {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return audio.ParseReaderAt(path, f, fi.Size())
	}
	raw, _, _, err := buffer.ReadFileBounded(path, buffer.MaxNonRegularBytes)
	if err != nil {
		return nil, err
	}
	return audio.Parse(path, raw)
}

func loadDocumentDisk(path string, head []byte, fi os.FileInfo, debug bool, reg *lang.Registry) (*loadedDoc, error) {
	if !epub.Sniff(path, head) && !pdfview.Sniff(head) && !torrent.Sniff(path, head) {
		return nil, nil
	}
	if fi != nil && fi.Mode().IsRegular() {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return loadDocumentAt(path, path, head, f, fi.Size(), debug, reg)
	}
	raw, _, _, err := buffer.ReadFileBounded(path, buffer.MaxNonRegularBytes)
	if err != nil {
		return nil, err
	}
	return loadDocumentAt(path, "", raw, bytes.NewReader(raw), int64(len(raw)), debug, reg)
}

func loadDocumentAt(name, diskPath string, head []byte, r io.ReaderAt, size int64, debug bool, reg *lang.Registry) (*loadedDoc, error) {
	if epub.Sniff(name, head) {
		stopWatch := guard.WatchOperation(debug, "epub.Parse:"+filepath.Base(name), 5*time.Second)
		book, err := epub.ParseReaderAt(name, r, size, true)
		stopWatch()
		if err == nil {
			buf := buffer.FromBytes(name+" [epub]", epub.RenderMarkdown(book))
			return &loadedDoc{
				origBuf:   buf,
				viewBuf:   buf,
				language:  reg.Detect("book.md", nil),
				epubBook:  book,
				forceWrap: true,
			}, nil
		}
	}
	if pdfview.Sniff(head) {
		stopWatch := guard.WatchOperation(debug, "pdf.Parse:"+filepath.Base(name), 5*time.Second)
		doc, err := pdfview.ParseReaderAt(name, r, size, true)
		stopWatch()
		if err == nil {
			if diskPath != "" {
				pdfview.EnrichFromPoppler(diskPath, doc)
			}
			buf := buffer.FromBytes(name+" [pdf]", pdfview.RenderText(doc))
			return &loadedDoc{
				origBuf:  buf,
				viewBuf:  buf,
				language: lang.Plain{},
				pdfDoc:   doc,
			}, nil
		}
	}
	if torrent.Sniff(name, head) && size > 0 && size <= 16*1024*1024 {
		raw := make([]byte, size)
		if n, err := r.ReadAt(raw, 0); err == nil || err == io.EOF {
			if ti, err := torrent.Parse(raw[:n]); err == nil {
				buf := buffer.FromBytes(name+" [torrent]", torrent.RenderSummary(ti))
				return &loadedDoc{
					origBuf:  buf,
					viewBuf:  buf,
					language: lang.Plain{},
				}, nil
			}
		}
	}
	return nil, nil
}

func handleBrowseAction(curPath *string, startLine *int, anchor *string, act nav.BrowseAction) bool {
	switch act {
	case nav.BrowsePrevSibling, nav.BrowseNextSibling:
		delta := +1
		if act == nav.BrowsePrevSibling {
			delta = -1
		}
		if next, _, _, ok := fsnav.StepSibling(*curPath, delta, false); ok {
			*curPath, *startLine, *anchor = next, 0, ""
			return true
		}
	case nav.BrowseParentDir:
		if abs, err := filepath.Abs(*curPath); err == nil {
			target := filepath.Dir(abs)
			if anc, _, aerr := fsnav.NearestExistingDir(target); aerr == nil {
				target = anc
			}
			*curPath, *startLine, *anchor = target, 0, ""
			return true
		}
	}
	return false
}

// dirCursorName returns the base name of lastPath when lastPath is a direct
// child of dir, so the directory browser keeps the cursor on the last viewed file.
func dirCursorName(dir, lastPath string) string {
	if lastPath == "" {
		return ""
	}
	absDir, err1 := filepath.Abs(dir)
	absLast, err2 := filepath.Abs(lastPath)
	if err1 != nil || err2 != nil || filepath.Dir(absLast) != absDir {
		return ""
	}
	return filepath.Base(absLast)
}

func viewInMemory(tty *term.TTY, name string, data []byte, cfg config.Config, reg *lang.Registry) error {
	if listing, isArch, err := openArchiveBytes(name, data); isArch && err == nil {
		cfgNested := cfg
		cfgNested.Browse = false
		_, err = archive.Run(tty, listing, cfgNested, false, func(n string, d []byte) error {
			return viewInMemory(tty, n, d, cfgNested, reg)
		})
		return err
	}
	if _, ok := audio.SniffFormat(name, data); ok {
		if info, err := audio.Parse(name, data); err == nil {
			_, err := audio.Run(tty, info, cfg, false)
			return err
		}
	}
	if _, ok := imageview.SniffFormat(data); ok {
		_, err := imageview.Run(tty, name, data, extractMetaLines(name, data, reg), cfg, false)
		return err
	}
	if doc, err := loadDocumentAt(name, "", data, bytes.NewReader(data), int64(len(data)), cfg.Debug, reg); err == nil && doc != nil {
		pCfg := cfg
		if doc.forceWrap {
			pCfg.Wrap = true
		}
		_, err := pager.New(doc.viewBuf, doc.language, pCfg, pager.Options{CanBack: true}).Run(tty)
		return err
	}
	buf, language := prepareTextOrHex(name, buffer.FromBytes(name, data), reg)
	_, err := pager.New(buf, language, cfg, pager.Options{CanBack: true}).Run(tty)
	return err
}

func prepareTextOrHex(name string, buf *buffer.Buffer, reg *lang.Registry) (*buffer.Buffer, lang.Language) {
	if buf.IsBinary() {
		return buffer.FromBytes(name+" [hex]", hex.Dump(buf.Bytes())), lang.Plain{}
	}
	var firstLine []byte
	if buf.LineCount() > 0 {
		firstLine = buf.Line(0)
	}
	return buf, reg.Detect(name, firstLine)
}
