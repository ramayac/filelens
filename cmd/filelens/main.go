package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/ramayac/filelens/internal/archive"
	"github.com/ramayac/filelens/internal/audio"
	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/hex"
	imageview "github.com/ramayac/filelens/internal/image"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/lang/all"
	"github.com/ramayac/filelens/internal/meta"
	"github.com/ramayac/filelens/internal/nav"
	"github.com/ramayac/filelens/internal/pager"
	"github.com/ramayac/filelens/internal/term"
	"github.com/ramayac/filelens/internal/torrent"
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

	reg := all.DefaultRegistry()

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

	if err := runInteractivePath(tty, cfg.Files[0], cfg, reg); err != nil {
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
		if torrent.Sniff(path, head) {
			if raw, err := os.ReadFile(path); err == nil {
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

	if cfg.MaskSecrets {
		if tr, ok := language.(lang.Transformer); ok && tr.ToggleKey() == 'S' {
			if masked, err := tr.Transform(buf.Bytes()); err == nil {
				buf = buffer.FromBytes(buf.Name(), masked)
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

func runInteractivePath(tty *term.TTY, initialPath string, cfg config.Config, reg *lang.Registry) error {
	var history nav.History
	curPath := initialPath
	startLine := 0
	anchor := ""

	for {
		head, err := readHead(curPath, 8192)
		if err != nil {
			return err
		}

		// 1. Zip or ISO 9660 archive (read-only inspector with in-memory drill-down)
		if archive.IsZip(head) || archive.IsISOFile(curPath) {
			var (
				listing *archive.Listing
				err     error
			)
			if archive.IsZip(head) {
				listing, err = archive.Open(curPath)
			} else {
				listing, err = archive.OpenISO(curPath)
			}
			if err != nil {
				return err
			}
			err = archive.Run(tty, listing, cfg, func(entryName string, entryData []byte) error {
				return viewInMemory(tty, entryName, entryData, cfg, reg)
			})
			_ = listing.Close()
			if err != nil {
				return err
			}
			if prev, ok := history.Back(nav.Frame{Path: curPath}); ok {
				curPath, startLine, anchor = prev.Path, prev.TopLine, ""
				continue
			}
			return nil
		}

		// 2. Audio (MP3 / FLAC tags + embedded cover art)
		if _, ok := audio.SniffFormat(curPath, head); ok {
			raw, err := os.ReadFile(curPath)
			if err != nil {
				return err
			}
			info, err := audio.Parse(curPath, raw)
			if err != nil {
				return err
			}
			if err := audio.Run(tty, info, cfg); err != nil {
				return err
			}
			if prev, ok := history.Back(nav.Frame{Path: curPath}); ok {
				curPath, startLine, anchor = prev.Path, prev.TopLine, ""
				continue
			}
			return nil
		}

		// 3. Image (Kitty / TrueColor half-block + EXIF/chunk metadata toggle)
		if _, ok := imageview.SniffFormat(head); ok {
			raw, err := os.ReadFile(curPath)
			if err != nil {
				return err
			}
			var metaLines []string
			if mi, err := meta.Extract(curPath, raw, reg); err == nil {
				metaLines = meta.FormatLines(mi)
			}
			if err := imageview.Run(tty, curPath, raw, metaLines, cfg); err != nil {
				return err
			}
			if prev, ok := history.Back(nav.Frame{Path: curPath}); ok {
				curPath, startLine, anchor = prev.Path, prev.TopLine, ""
				continue
			}
			return nil
		}

		// 3b. BitTorrent (.torrent)
		if torrent.Sniff(curPath, head) {
			raw, err := os.ReadFile(curPath)
			if err != nil {
				return err
			}
			if ti, err := torrent.Parse(raw); err == nil {
				tBuf := buffer.FromBytes(curPath+" [torrent]", torrent.RenderSummary(ti))
				return runPagerLoop(tty, curPath, 0, tBuf, tBuf, lang.Plain{}, cfg, reg, &history)
			}
		}

		// 4. Text / Code / Gzip / Binary (hex dump)
		buf, err := buffer.OpenFile(curPath)
		if err != nil {
			return err
		}
		viewBuf := buf
		var language lang.Language = lang.Plain{}
		if buf.IsBinary() {
			viewBuf = buffer.FromBytes(curPath+" [hex]", hex.Dump(buf.Bytes()))
		} else {
			var firstLine []byte
			if buf.LineCount() > 0 {
				firstLine = buf.Line(0)
			}
			language = reg.Detect(curPath, firstLine)
		}

		if anchor != "" {
			startLine = nav.FindHeadingLine(viewBuf, anchor)
			anchor = ""
		}

		_, hasBack := history.Back(nav.Frame{})
		// Restore peeked frame if we had one
		canBack := false
		if hasBack {
			// Re-check cleanly without mutating: track via helper
			canBack = true
		}
		// Undo the peek above: better to just track CanBack cleanly on history!
		_ = canBack
		_ = hasBack
		return runPagerLoop(tty, curPath, startLine, buf, viewBuf, language, cfg, reg, &history)
	}
}

func runPagerLoop(tty *term.TTY, curPath string, startLine int, origBuf, viewBuf *buffer.Buffer, language lang.Language, cfg config.Config, reg *lang.Registry, history *nav.History) error {
	defer origBuf.Close()
	p := pager.New(viewBuf, language, cfg, pager.Options{StartLine: startLine, CanBack: true})
	res, err := p.Run(tty)
	if err != nil {
		return err
	}
	switch res.Action {
	case pager.ActionFollowLink:
		if target, ok := nav.ResolveLink(curPath, res.Link); ok {
			history.Push(nav.Frame{Path: curPath, TopLine: res.TopLine})
			_ = origBuf.Close()
			return runInteractiveFrom(tty, target.Path, 0, target.Anchor, cfg, reg, history)
		}
		return runPagerLoop(tty, curPath, res.TopLine, origBuf, viewBuf, language, cfg, reg, history)
	case pager.ActionBack:
		if prev, ok := history.Back(nav.Frame{Path: curPath, TopLine: res.TopLine}); ok {
			_ = origBuf.Close()
			return runInteractiveFrom(tty, prev.Path, prev.TopLine, "", cfg, reg, history)
		}
		return nil
	case pager.ActionForward:
		if next, ok := history.Forward(nav.Frame{Path: curPath, TopLine: res.TopLine}); ok {
			_ = origBuf.Close()
			return runInteractiveFrom(tty, next.Path, next.TopLine, "", cfg, reg, history)
		}
		return runPagerLoop(tty, curPath, res.TopLine, origBuf, viewBuf, language, cfg, reg, history)
	default:
		return nil
	}
}

func runInteractiveFrom(tty *term.TTY, path string, startLine int, anchor string, cfg config.Config, reg *lang.Registry, history *nav.History) error {
	head, err := readHead(path, 8192)
	if err != nil {
		return err
	}
	if archive.IsZip(head) || archive.IsISOFile(path) {
		var (
			listing *archive.Listing
			err     error
		)
		if archive.IsZip(head) {
			listing, err = archive.Open(path)
		} else {
			listing, err = archive.OpenISO(path)
		}
		if err != nil {
			return err
		}
		err = archive.Run(tty, listing, cfg, func(entryName string, entryData []byte) error {
			return viewInMemory(tty, entryName, entryData, cfg, reg)
		})
		_ = listing.Close()
		return err
	}
	if _, ok := audio.SniffFormat(path, head); ok {
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := audio.Parse(path, raw)
		if err != nil {
			return err
		}
		return audio.Run(tty, info, cfg)
	}
	if _, ok := imageview.SniffFormat(head); ok {
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var metaLines []string
		if mi, err := meta.Extract(path, raw, reg); err == nil {
			metaLines = meta.FormatLines(mi)
		}
		return imageview.Run(tty, path, raw, metaLines, cfg)
	}
	if torrent.Sniff(path, head) {
		if raw, err := os.ReadFile(path); err == nil {
			if ti, err := torrent.Parse(raw); err == nil {
				tBuf := buffer.FromBytes(path+" [torrent]", torrent.RenderSummary(ti))
				return runPagerLoop(tty, path, 0, tBuf, tBuf, lang.Plain{}, cfg, reg, history)
			}
		}
	}
	buf, err := buffer.OpenFile(path)
	if err != nil {
		return err
	}
	viewBuf := buf
	var language lang.Language = lang.Plain{}
	if buf.IsBinary() {
		viewBuf = buffer.FromBytes(path+" [hex]", hex.Dump(buf.Bytes()))
	} else {
		var firstLine []byte
		if buf.LineCount() > 0 {
			firstLine = buf.Line(0)
		}
		language = reg.Detect(path, firstLine)
	}
	if anchor != "" {
		startLine = nav.FindHeadingLine(viewBuf, anchor)
	}
	return runPagerLoop(tty, path, startLine, buf, viewBuf, language, cfg, reg, history)
}

func viewInMemory(tty *term.TTY, name string, data []byte, cfg config.Config, reg *lang.Registry) error {
	if _, ok := audio.SniffFormat(name, data); ok {
		if info, err := audio.Parse(name, data); err == nil {
			return audio.Run(tty, info, cfg)
		}
	}
	if _, ok := imageview.SniffFormat(data); ok {
		var metaLines []string
		if mi, err := meta.Extract(name, data, reg); err == nil {
			metaLines = meta.FormatLines(mi)
		}
		return imageview.Run(tty, name, data, metaLines, cfg)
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
	p := pager.New(buf, language, cfg, pager.Options{CanBack: true})
	_, err := p.Run(tty)
	return err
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
