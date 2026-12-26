package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/ramayac/filelens/internal/archive"
	"github.com/ramayac/filelens/internal/audio"
	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/fsnav"
	"github.com/ramayac/filelens/internal/guard"
	imageview "github.com/ramayac/filelens/internal/image"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/lang/all"
	"github.com/ramayac/filelens/internal/meta"
	"github.com/ramayac/filelens/internal/pager"
	"github.com/ramayac/filelens/internal/term"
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
		rep, err := upgrade.RunWithOptions(upgrade.Options{
			FromSource:         cfg.FromSource,
			RequireAttestation: cfg.RequireAttestation,
			CurrentVersion:     version,
		})
		if cfg.JSONOutput && rep != nil {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(rep)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		return 0
	}

	reg := all.DefaultRegistry()
	guard.ApplyMemoryLimit(os.Getenv)

	stdinIsTTY := term.IsTerminal(os.Stdin)
	stdoutIsTTY := term.IsTerminal(os.Stdout)

	// 1. Unified metadata-only mode (-m / --meta / --json)
	if cfg.MetaOnly {
		if len(cfg.Files) == 0 && stdinIsTTY {
			cfg.Files = []string{"."}
		}
		return runMetaMode(cfg, reg)
	}

	// 2. Non-interactive Cat / Pane mode (piped stdout, --cat, or --lines M-N)
	if cfg.CatMode || cfg.Pane.Enabled || !stdoutIsTTY {
		if len(cfg.Files) == 0 && stdinIsTTY {
			fmt.Fprint(os.Stderr, config.UsageText(version))
			return 2
		}
		return runNonInteractive(cfg, reg)
	}

	// Bare `fl` in an interactive terminal opens the read-only directory browser on "."
	if len(cfg.Files) == 0 && stdinIsTTY {
		cfg.Files = []string{"."}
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
		data, err := io.ReadAll(io.LimitReader(os.Stdin, buffer.MaxNonRegularBytes))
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
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, buffer.MaxNonRegularBytes))
		if err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		buf, language := prepareTextOrHex("stdin", buffer.FromBytes("stdin", raw), reg)
		return emitBuffer(buf, language, cfg)
	}

	multi := len(cfg.Files) > 1
	for idx, path := range cfg.Files {
		if multi {
			if idx > 0 {
				fmt.Fprintln(os.Stdout)
			}
			fmt.Fprintf(os.Stdout, "==> %s <==\n", path)
		}

		if fi, err := os.Stat(path); err == nil && fi.IsDir() {
			entries, trunc, err := fsnav.ListDir(path, false)
			if err != nil {
				fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
				return 1
			}
			if err := fsnav.RenderCat(os.Stdout, path, entries, trunc, cfg.NoColor); err != nil {
				fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
				return 1
			}
			continue
		}

		head, fi, err := buffer.ReadHead(path, 8192)
		if err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}

		if listing, isArch, err := openArchiveDisk(path, head); isArch {
			if err != nil {
				fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
				return 1
			}
			if cfg.Pane.Enabled {
				var ab bytes.Buffer
				_ = archive.RenderCat(&ab, listing, cfg.NoColor)
				_ = listing.Close()
				lineCfg := cfg
				lineCfg.LineNumbers = false
				if code := emitBuffer(buffer.FromBytes(path, ab.Bytes()), lang.Plain{}, lineCfg); code != 0 {
					return code
				}
				continue
			}
			_ = archive.RenderCat(os.Stdout, listing, cfg.NoColor)
			_ = listing.Close()
			continue
		}

		_, isAudio := audio.SniffFormat(path, head)
		_, isImage := imageview.SniffFormat(head)
		if isAudio || isImage {
			if info, err := meta.Extract(path, nil, reg); err == nil {
				_ = meta.FormatTable(os.Stdout, info, cfg.NoColor)
				continue
			}
		}

		if doc, err := loadDocumentDisk(path, head, fi, cfg.Debug, reg); err == nil && doc != nil {
			docCfg := cfg
			if doc.epubBook != nil && !cfg.Pane.Enabled {
				docCfg.LineNumbers = false
			}
			code := emitBuffer(doc.viewBuf, doc.language, docCfg)
			_ = doc.origBuf.Close()
			if code != 0 {
				return code
			}
			continue
		}

		buf, err := buffer.OpenFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		viewBuf, language := prepareTextOrHex(buf.Name(), buf, reg)
		code := emitBuffer(viewBuf, language, cfg)
		_ = buf.Close()
		if code != 0 {
			return code
		}
	}
	return 0
}

func emitBuffer(buf *buffer.Buffer, language lang.Language, cfg config.Config) int {
	buf, _ = pager.ApplyAutoTransform(buf, language, cfg)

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
