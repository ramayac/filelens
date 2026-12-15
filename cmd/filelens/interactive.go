package main

import (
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

	prevPath := ""
	for {
		debugLog(cfg, "opening %s (line=%d anchor=%q browse=%v)", curPath, startLine, anchor, cfg.Browse)
		lastPath := prevPath
		prevPath = curPath

		// 0. Directory target -> read-only directory browser (auto-enables Browse Mode)
		if fi, err := os.Stat(curPath); err == nil && fi.IsDir() {
			cfg.Browse = true
			metaFn := func(p string) []string {
				if mi, err := meta.Extract(p, nil, reg); err == nil {
					return meta.FormatLines(mi)
				}
				return nil
			}
			dRes, err := fsnav.RunDir(tty, curPath, dirCursorName(curPath, lastPath), cfg, metaFn)
			if err != nil {
				return err
			}
			if dRes.Action == fsnav.DirOpenFile {
				curPath, startLine, anchor = dRes.Path, 0, ""
				continue
			}
			return nil
		}

		head, err := readHead(curPath, 8192)
		if err != nil {
			return err
		}

		// 1. Zip or ISO 9660 archive (read-only inspector with in-memory drill-down)
		// EPUB files are ZIP containers handled as books in section 4 below.
		isEPUB := epub.Sniff(curPath, head)
		isZip := archive.IsZip(head) && !isEPUB
		if isZip || archive.IsISOFile(curPath) {
			listing, err := openArchive(curPath, isZip)
			if err != nil {
				return err
			}
			act, err := archive.Run(tty, listing, cfg, func(entryName string, entryData []byte) error {
				return viewInMemory(tty, entryName, entryData, cfg, reg)
			})
			_ = listing.Close()
			if err != nil {
				return err
			}
			if handleBrowseAction(&curPath, &startLine, &anchor, act) {
				continue
			}
			if popOrExit(curPath, 0) {
				continue
			}
			return nil
		}

		// 2. Audio (MP3 / FLAC tags + embedded cover art)
		if _, ok := audio.SniffFormat(curPath, head); ok {
			raw, err := readFileBounded(curPath, buffer.MaxNonRegularBytes)
			if err != nil {
				return err
			}
			info, err := audio.Parse(curPath, raw)
			if err != nil {
				return err
			}
			act, err := audio.Run(tty, info, cfg)
			if err != nil {
				return err
			}
			if handleBrowseAction(&curPath, &startLine, &anchor, act) {
				continue
			}
			if popOrExit(curPath, 0) {
				continue
			}
			return nil
		}

		// 3. Image (Kitty / TrueColor half-block + EXIF/chunk metadata toggle)
		if _, ok := imageview.SniffFormat(head); ok {
			raw, err := readFileBounded(curPath, buffer.MaxNonRegularBytes)
			if err != nil {
				return err
			}
			var metaLines []string
			if mi, err := meta.Extract(curPath, raw, reg); err == nil {
				metaLines = meta.FormatLines(mi)
			}
			act, err := imageview.Run(tty, curPath, raw, metaLines, cfg)
			if err != nil {
				return err
			}
			if handleBrowseAction(&curPath, &startLine, &anchor, act) {
				continue
			}
			if popOrExit(curPath, 0) {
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

		if isEPUB {
			if raw, err := readFileBounded(curPath, buffer.MaxNonRegularBytes); err == nil {
				stopWatch := guard.WatchOperation(cfg.Debug, "epub.Parse:"+filepath.Base(curPath), 5*time.Second)
				book, err := epub.Parse(curPath, raw)
				stopWatch()
				if err == nil {
					epubBook = book
					origBuf = buffer.FromBytes(curPath+" [epub]", epub.RenderMarkdown(book))
					viewBuf = origBuf
					language = reg.Detect("book.md", nil)
					pagerCfg.Wrap = true
				}
			}
		}

		if origBuf == nil && pdfview.Sniff(head) {
			if raw, err := readFileBounded(curPath, buffer.MaxNonRegularBytes); err == nil {
				stopWatch := guard.WatchOperation(cfg.Debug, "pdf.Parse:"+filepath.Base(curPath), 5*time.Second)
				doc, err := pdfview.Parse(curPath, raw)
				stopWatch()
				if err == nil {
					pdfview.EnrichFromPoppler(curPath, doc)
					pdfDoc = doc
					origBuf = buffer.FromBytes(curPath+" [pdf]", pdfview.RenderText(doc))
					viewBuf = origBuf
				}
			}
		}

		if origBuf == nil && torrent.Sniff(curPath, head) {
			if raw, err := readFileBounded(curPath, buffer.MaxNonRegularBytes); err == nil {
				if ti, err := torrent.Parse(raw); err == nil {
					origBuf = buffer.FromBytes(curPath+" [torrent]", torrent.RenderSummary(ti))
					viewBuf = origBuf
				}
			}
		}

		if origBuf == nil {
			origBuf, err = buffer.OpenFile(curPath)
			if err != nil {
				return err
			}
			viewBuf = origBuf
			if origBuf.IsBinary() {
				viewBuf = buffer.FromBytes(curPath+" [hex]", hex.Dump(origBuf.Bytes()))
			} else {
				var firstLine []byte
				if origBuf.LineCount() > 0 {
					firstLine = origBuf.Line(0)
				}
				language = reg.Detect(curPath, firstLine)
			}
		}

		if anchor != "" {
			startLine = nav.FindHeadingLine(viewBuf, anchor)
			anchor = ""
		}

		var sibBadge string
		if cfg.Browse {
			sibBadge = fsnav.SiblingBadge(curPath, false)
		}
		p := pager.New(viewBuf, language, pagerCfg, pager.Options{
			StartLine:     startLine,
			CanBack:       history.CanBack(),
			CanForward:    history.CanForward(),
			MultiFile:     multiFile,
			AllowVisual:   pdfDoc != nil || (epubBook != nil && len(epubBook.CoverData) > 0),
			SiblingBadge:  sibBadge,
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
			if multiFile {
				fileIdx = (fileIdx + 1) % len(files)
				curPath, startLine, anchor = files[fileIdx], 0, ""
			}
		case pager.ActionPrevFile:
			if multiFile {
				fileIdx = (fileIdx - 1 + len(files)) % len(files)
				curPath, startLine, anchor = files[fileIdx], 0, ""
			}
		case pager.ActionPrevSibling:
			handleBrowseAction(&curPath, &startLine, &anchor, nav.BrowsePrevSibling)
		case pager.ActionNextSibling:
			handleBrowseAction(&curPath, &startLine, &anchor, nav.BrowseNextSibling)
		case pager.ActionOpenParentDir:
			handleBrowseAction(&curPath, &startLine, &anchor, nav.BrowseParentDir)
		case pager.ActionToggleVisual:
			if epubBook != nil && len(epubBook.CoverData) > 0 {
				var metaLines []string
				if mi, err := meta.Extract(curPath, nil, reg); err == nil {
					metaLines = meta.FormatLines(mi)
				}
				covCfg := cfg
				covCfg.Browse = false
				_, _ = imageview.Run(tty, filepath.Base(curPath)+" [cover]", epubBook.CoverData, metaLines, covCfg)
				startLine = res.TopLine
				continue
			}
			if pdfDoc != nil {
				if pdfview.VisualTool() == "" {
					statusMsg = "visual PDF requires pdftoppm (brew install poppler) or mutool"
					startLine = res.TopLine
					continue
				}
				vAct, err := pdfview.RunVisual(tty, curPath, pdfDoc, cfg)
				if err != nil {
					debugLog(cfg, "visual PDF error: %v", err)
					statusMsg = "visual PDF error: " + err.Error()
					startLine = res.TopLine
					continue
				}
				if vAct == nav.BrowseSwitchToText {
					startLine = res.TopLine
				} else if !handleBrowseAction(&curPath, &startLine, &anchor, vAct) {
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

func handleBrowseAction(curPath *string, startLine *int, anchor *string, act nav.BrowseAction) bool {
	switch act {
	case nav.BrowsePrevSibling:
		if next, _, _, ok := fsnav.StepSibling(*curPath, -1, false); ok {
			*curPath, *startLine, *anchor = next, 0, ""
			return true
		}
	case nav.BrowseNextSibling:
		if next, _, _, ok := fsnav.StepSibling(*curPath, +1, false); ok {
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
	if epub.Sniff(name, data) {
		if book, err := epub.Parse(name, data); err == nil {
			buf := buffer.FromBytes(name+" [epub]", epub.RenderMarkdown(book))
			cfgWrap := cfg
			cfgWrap.Wrap = true
			_, err := pager.New(buf, reg.Detect("book.md", nil), cfgWrap, pager.Options{CanBack: true}).Run(tty)
			return err
		}
	}
	if archive.IsZip(data) {
		if listing, err := archive.FromBytes(name, data); err == nil {
			cfgNested := cfg
			cfgNested.Browse = false
			_, err = archive.Run(tty, listing, cfgNested, func(n string, d []byte) error {
				return viewInMemory(tty, n, d, cfgNested, reg)
			})
			return err
		}
	}
	if _, ok := audio.SniffFormat(name, data); ok {
		if info, err := audio.Parse(name, data); err == nil {
			_, err := audio.Run(tty, info, cfg)
			return err
		}
	}
	if _, ok := imageview.SniffFormat(data); ok {
		var metaLines []string
		if mi, err := meta.Extract(name, data, reg); err == nil {
			metaLines = meta.FormatLines(mi)
		}
		_, err := imageview.Run(tty, name, data, metaLines, cfg)
		return err
	}
	if pdfview.Sniff(data) {
		if doc, err := pdfview.Parse(name, data); err == nil {
			buf := buffer.FromBytes(name+" [pdf]", pdfview.RenderText(doc))
			_, err := pager.New(buf, lang.Plain{}, cfg, pager.Options{CanBack: true}).Run(tty)
			return err
		}
	}
	if torrent.Sniff(name, data) {
		if ti, err := torrent.Parse(data); err == nil {
			buf := buffer.FromBytes(name+" [torrent]", torrent.RenderSummary(ti))
			_, err := pager.New(buf, lang.Plain{}, cfg, pager.Options{CanBack: true}).Run(tty)
			return err
		}
	}
	buf := buffer.FromBytes(name, data)
	var language lang.Language = lang.Plain{}
	if buf.IsBinary() {
		buf = buffer.FromBytes(name+" [hex]", hex.Dump(data))
	} else {
		var firstLine []byte
		if buf.LineCount() > 0 {
			firstLine = buf.Line(0)
		}
		language = reg.Detect(name, firstLine)
	}
	_, err := pager.New(buf, language, cfg, pager.Options{CanBack: true}).Run(tty)
	return err
}
