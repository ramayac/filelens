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
	"github.com/ramayac/filelens/internal/epub"
	"github.com/ramayac/filelens/internal/guard"
	"github.com/ramayac/filelens/internal/hex"
	imageview "github.com/ramayac/filelens/internal/image"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/lang/all"
	"github.com/ramayac/filelens/internal/meta"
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
