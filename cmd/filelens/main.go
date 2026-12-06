package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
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
	"github.com/ramayac/filelens/internal/lang/all"
	"github.com/ramayac/filelens/internal/meta"
	"github.com/ramayac/filelens/internal/nav"
	"github.com/ramayac/filelens/internal/pager"
	pdfview "github.com/ramayac/filelens/internal/pdf"
	"github.com/ramayac/filelens/internal/term"
	"github.com/ramayac/filelens/internal/torrent"
	"github.com/ramayac/filelens/internal/upgrade"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	cfg, err := config.Parse(args, os.Getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
		return 2
	}
	if cfg.ShowHelp {
		fmt.Fprint(os.Stdout, config.UsageText(version))
		return 0
	}
	if cfg.ShowVersion {
		fmt.Fprintf(os.Stdout, "filelens %s (commit %s, built %s)\n", version, commit, date)
		return 0
	}
	if cfg.Upgrade {
		if _, err := upgrade.RunWithOptions(upgrade.Options{
			FromSource:         cfg.FromSource,
			RequireAttestation: cfg.RequireAttestation,
			CurrentVersion:     version,
		}); err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		return 0
	}

	reg := all.DefaultRegistry()
	guard.ApplyMemoryLimit(os.Getenv)

	// 1. Unified metadata-only mode (-m / --meta / --json)
	if cfg.MetaOnly {
		return runMetaMode(cfg, reg)
	}

	// Determine input source (file or stdin)
	stdinIsTTY := term.IsTerminal(os.Stdin)
	stdoutIsTTY := term.IsTerminal(os.Stdout)

	if len(cfg.Files) == 0 && stdinIsTTY {
		fmt.Fprint(os.Stderr, config.UsageText(version))
		return 2
	}

	// 2. Non-interactive Cat / Pane mode (piped stdout, --cat, or --lines M-N)
	if cfg.CatMode || cfg.Pane.Enabled || !stdoutIsTTY {
		return runNonInteractive(cfg, reg)
	}

	// 3. Interactive TTY mode
	tty, err := term.OpenTTY(cfg.Mouse)
	if err != nil {
		fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
		return 1
	}
	defer tty.Restore()

	// Guarantee clean terminal restoration on SIGINT/SIGTERM (12-factor disposability).
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		tty.Restore()
		os.Exit(130)
	}()

	if len(cfg.Files) == 0 {
		// Piped stdin -> interactive pager with /dev/tty keyboard
		buf := buffer.FromReaderAsync("stdin", os.Stdin)
		defer buf.Close()
		p := pager.New(buf, lang.Plain{}, cfg, pager.Options{})
		if _, err := p.Run(tty); err != nil {
			tty.Restore()
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		return 0
	}

	if err := runInteractive(tty, cfg.Files, cfg, reg); err != nil {
		tty.Restore()
		fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
		return 1
	}
	return 0
}

func runMetaMode(cfg config.Config, reg *lang.Registry) int {
	var infos []*meta.Info
	if len(cfg.Files) == 0 {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		info, err := meta.Extract("stdin", data, reg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		infos = append(infos, info)
	} else {
		for _, f := range cfg.Files {
			info, err := meta.Extract(f, nil, reg)
			if err != nil {
				fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
				return 1
			}
			infos = append(infos, info)
		}
	}

	if cfg.JSONOutput {
		if err := meta.FormatJSON(os.Stdout, infos); err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		return 0
	}
	for i, info := range infos {
		if i > 0 {
			fmt.Fprintln(os.Stdout)
		}
		if err := meta.FormatTable(os.Stdout, info, cfg.NoColor); err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
	}
	return 0
}

func runNonInteractive(cfg config.Config, reg *lang.Registry) int {
	if len(cfg.Files) == 0 {
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		buf := buffer.FromBytes("stdin", raw)
		return emitBuffer(buf, cfg, reg)
	}

	for _, path := range cfg.Files {
		head, err := readHead(path, 8192)
		if err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		if epub.Sniff(path, head) {
			if raw, err := readFileBounded(path, buffer.MaxNonRegularBytes); err == nil {
				if book, err := epub.Parse(path, raw); err == nil {
					_, _ = os.Stdout.Write(epub.RenderMarkdown(book))
					continue
				}
			}
		}
		if archive.IsZip(head) {
			listing, err := archive.Open(path)
			if err != nil {
				fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
				return 1
			}
			_ = archive.RenderCat(os.Stdout, listing, cfg.NoColor)
			_ = listing.Close()
			continue
		}
		if archive.IsISOFile(path) {
			listing, err := archive.OpenISO(path)
			if err != nil {
				fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
				return 1
			}
			_ = archive.RenderCat(os.Stdout, listing, cfg.NoColor)
			_ = listing.Close()
			continue
		}
		if pdfview.Sniff(head) {
			if raw, err := readFileBounded(path, buffer.MaxNonRegularBytes); err == nil {
				if doc, err := pdfview.Parse(path, raw); err == nil {
					_, _ = os.Stdout.Write(pdfview.RenderText(doc))
					continue
				}
			}
		}
		if torrent.Sniff(path, head) {
			if raw, err := readFileBounded(path, buffer.MaxNonRegularBytes); err == nil {
				if ti, err := torrent.Parse(raw); err == nil {
					_, _ = os.Stdout.Write(torrent.RenderSummary(ti))
					continue
				}
			}
		}
		if _, ok := audio.SniffFormat(path, head); ok {
			info, err := meta.Extract(path, nil, reg)
			if err == nil {
				_ = meta.FormatTable(os.Stdout, info, cfg.NoColor)
				continue
			}
		}
		if _, ok := imageview.SniffFormat(head); ok {
			info, err := meta.Extract(path, nil, reg)
			if err == nil {
				_ = meta.FormatTable(os.Stdout, info, cfg.NoColor)
				continue
			}
		}

		buf, err := buffer.OpenFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		code := emitBuffer(buf, cfg, reg)
		_ = buf.Close()
		if code != 0 {
			return code
		}
	}
	return 0
}

func emitBuffer(buf *buffer.Buffer, cfg config.Config, reg *lang.Registry) int {
	if buf.IsBinary() {
		buf = buffer.FromBytes(buf.Name(), hex.Dump(buf.Bytes()))
	}
	var firstLine []byte
	if buf.LineCount() > 0 {
		firstLine = buf.Line(0)
	}
	language := reg.Detect(buf.Name(), firstLine)

	if tr, ok := language.(lang.Transformer); ok && buf.Size() <= guard.MaxTransformBytes {
		if cfg.MaskSecrets && tr.ToggleKey() == 'S' {
			if masked, err := tr.Transform(buf.Bytes()); err == nil {
				buf = buffer.FromBytes(buf.Name(), masked)
			}
		} else if cfg.CSVTable && tr.ToggleKey() == 't' {
			if tbl, err := tr.Transform(buf.Bytes()); err == nil {
				buf = buffer.FromBytes(buf.Name(), tbl)
			}
		}
	}

	var err error
	if cfg.Pane.Enabled {
		err = pager.RenderRange(os.Stdout, buf, language, cfg, cfg.Pane.Start, cfg.Pane.End)
	} else {
		err = pager.RenderCat(os.Stdout, buf, language, cfg)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
		return 1
	}
	return 0
}

func debugLog(cfg config.Config, format string, args ...any) {
	if cfg.Debug {
		fmt.Fprintf(os.Stderr, "[filelens debug] "+format+"\n", args...)
	}
}

func openArchive(path string, isZip bool) (*archive.Listing, error) {
	if isZip {
		return archive.Open(path)
	}
	return archive.OpenISO(path)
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

	prevPath := ""
	for {
		debugLog(cfg, "opening %s (line=%d anchor=%q browse=%v)", curPath, startLine, anchor, cfg.Browse)
		lastPath := prevPath
		prevPath = curPath

		// 0. Directory target -> read-only directory browser (auto-enables Browse Mode)
		if fi, err := os.Stat(curPath); err == nil && fi.IsDir() {
			cfg.Browse = true
			dRes, err := fsnav.RunDir(tty, curPath, dirCursorName(curPath, lastPath), cfg)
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
			if handleArchiveBrowse(&curPath, &startLine, &anchor, act) {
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
			if handleMediaBrowse(&curPath, &startLine, &anchor, act) {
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
			if handleMediaBrowse(&curPath, &startLine, &anchor, act) {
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
			if target, ok := nav.ResolveLink(curPath, res.Link); ok {
				history.Push(nav.Frame{Path: curPath, TopLine: res.TopLine})
				curPath, startLine, anchor = target.Path, 0, target.Anchor
			} else {
				debugLog(cfg, "unresolved link %q from %s", res.Link.Target, curPath)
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
			if next, _, _, ok := fsnav.StepSibling(curPath, -1, false); ok {
				curPath, startLine, anchor = next, 0, ""
			}
		case pager.ActionNextSibling:
			if next, _, _, ok := fsnav.StepSibling(curPath, +1, false); ok {
				curPath, startLine, anchor = next, 0, ""
			}
		case pager.ActionOpenParentDir:
			if abs, err := filepath.Abs(curPath); err == nil {
				curPath, startLine, anchor = filepath.Dir(abs), 0, ""
			}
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
				switch vAct {
				case pdfview.VisualSwitchToText:
					startLine = res.TopLine
				case pdfview.VisualPrevSibling:
					if next, _, _, ok := fsnav.StepSibling(curPath, -1, false); ok {
						curPath, startLine, anchor = next, 0, ""
					}
				case pdfview.VisualNextSibling:
					if next, _, _, ok := fsnav.StepSibling(curPath, +1, false); ok {
						curPath, startLine, anchor = next, 0, ""
					}
				case pdfview.VisualParentDir:
					if abs, err := filepath.Abs(curPath); err == nil {
						curPath, startLine, anchor = filepath.Dir(abs), 0, ""
					}
				default:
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

func handleMediaBrowse(curPath *string, startLine *int, anchor *string, act imageview.NavAction) bool {
	switch act {
	case imageview.NavPrevSibling:
		if next, _, _, ok := fsnav.StepSibling(*curPath, -1, false); ok {
			*curPath, *startLine, *anchor = next, 0, ""
			return true
		}
	case imageview.NavNextSibling:
		if next, _, _, ok := fsnav.StepSibling(*curPath, +1, false); ok {
			*curPath, *startLine, *anchor = next, 0, ""
			return true
		}
	case imageview.NavParentDir:
		if abs, err := filepath.Abs(*curPath); err == nil {
			*curPath, *startLine, *anchor = filepath.Dir(abs), 0, ""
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

func handleArchiveBrowse(curPath *string, startLine *int, anchor *string, act archive.NavAction) bool {
	switch act {
	case archive.NavPrevSibling:
		return handleMediaBrowse(curPath, startLine, anchor, imageview.NavPrevSibling)
	case archive.NavNextSibling:
		return handleMediaBrowse(curPath, startLine, anchor, imageview.NavNextSibling)
	case archive.NavParentDir:
		return handleMediaBrowse(curPath, startLine, anchor, imageview.NavParentDir)
	}
	return false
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

func readFileBounded(path string, maxBytes int64) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if err := buffer.ValidatePathMode(path, fi); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func readHead(path string, n int) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if err := buffer.ValidatePathMode(path, fi); err != nil {
		return nil, err
	}
	if path == "/dev/null" && fi.Mode()&os.ModeCharDevice != 0 {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	readN, err := f.Read(buf)
	if err != nil && err != io.EOF {
		return nil, err
	}
	return buf[:readN], nil
}
