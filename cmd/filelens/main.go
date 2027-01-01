package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/ramayac/filelens/internal/buffer"
	"github.com/ramayac/filelens/internal/config"
	"github.com/ramayac/filelens/internal/fsnav"
	"github.com/ramayac/filelens/internal/graph"
	"github.com/ramayac/filelens/internal/guard"
	"github.com/ramayac/filelens/internal/lang"
	"github.com/ramayac/filelens/internal/lang/all"
	"github.com/ramayac/filelens/internal/meta"
	"github.com/ramayac/filelens/internal/pager"
	"github.com/ramayac/filelens/internal/plugin"
	"github.com/ramayac/filelens/internal/plugin/builtins"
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

	host := builtins.NewDefaultHost()
	cfgPath := plugin.ResolveConfigPath(os.Getenv)
	host.SetConfigPath(cfgPath)
	fileConfigs, err := plugin.LoadFileConfigs(cfgPath, host)
	if err != nil {
		fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
		return 2
	}
	if err := host.Sync(fileConfigs, cfg); err != nil {
		fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
		return 2
	}

	if cfg.ListPlugins {
		if cfg.JSONOutput {
			if err := plugin.FormatListJSON(os.Stdout, host.Infos(), cfgPath); err != nil {
				fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
				return 1
			}
			return 0
		}
		if err := plugin.FormatListTable(os.Stdout, host.Infos(), cfgPath, cfg.NoColor); err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		return 0
	}

	reg := all.DefaultRegistry()
	guard.ApplyMemoryLimit(os.Getenv)

	stdinIsTTY := term.IsTerminal(os.Stdin)
	stdoutIsTTY := term.IsTerminal(os.Stdout)

	// 0. Directory graph JSON mode (--graph)
	if cfg.Graph {
		root := "."
		if len(cfg.Files) > 0 {
			root = cfg.Files[0]
		}
		g, err := graph.Build(root, graph.Options{
			Depth:         cfg.GraphDepth,
			DepthSet:      cfg.GraphDepthSet,
			PeekLines:     cfg.GraphPeek,
			PeekBytes:     cfg.GraphPeekBytes,
			IncludeMeta:   cfg.MetaOnly,
			IncludeHidden: cfg.GraphAll,
			MaxNodes:      cfg.GraphMaxNodes,
			MaxBytes:      cfg.GraphMaxBytes,
			MetaOpts:      host.MetaExtractOptions(),
		}, reg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		if err := graph.WriteJSON(os.Stdout, g); err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		return 0
	}

	// 1. Unified metadata-only mode (-m / --meta / --json)
	if cfg.MetaOnly {
		if len(cfg.Files) == 0 && stdinIsTTY {
			cfg.Files = []string{"."}
		}
		return runMetaMode(cfg, reg, host)
	}

	// 2. Non-interactive Cat / Pane mode (piped stdout, --cat, or --lines M-N)
	if cfg.CatMode || cfg.Pane.Enabled || !stdoutIsTTY {
		if len(cfg.Files) == 0 && stdinIsTTY {
			fmt.Fprint(os.Stderr, config.UsageText(version))
			return 2
		}
		return runNonInteractive(cfg, reg, host)
	}

	// Bare `fl` in an interactive terminal opens the read-only directory browser on "."
	if len(cfg.Files) == 0 && stdinIsTTY {
		cfg.Files = []string{"."}
	}

	// 3. Interactive TTY mode (--ocr applies only to --cat and -m/--meta modes;
	// interactive viewers expose on-demand 'o' and 'b' shortcuts without startup stalls).
	if cfg.OCR {
		cfg.OCR = false
		host.SetConfig(cfg)
	}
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
		topLine := 0
		for {
			p := pager.New(buf, lang.Plain{}, cfg, pager.Options{StartLine: topLine})
			res, err := p.Run(tty)
			if err != nil {
				tty.Restore()
				fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
				return 1
			}
			if res.Action == pager.ActionOpenPlugins {
				topLine = res.TopLine
				_ = plugin.RunDrawer(tty, host, cfg)
				continue
			}
			return 0
		}
	}

	if err := runInteractive(tty, cfg.Files, cfg, reg, host); err != nil {
		tty.Restore()
		fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
		return 1
	}
	return 0
}

func runMetaMode(cfg config.Config, reg *lang.Registry, host *plugin.Host) int {
	opts := host.MetaExtractOptions()
	var infos []*meta.Info
	if len(cfg.Files) == 0 {
		data, err := io.ReadAll(io.LimitReader(os.Stdin, buffer.MaxNonRegularBytes))
		if err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		info, err := meta.ExtractWithOptions("stdin", data, reg, opts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		infos = append(infos, info)
	} else {
		for _, f := range cfg.Files {
			info, err := meta.ExtractWithOptions(f, nil, reg, opts)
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

func runNonInteractive(cfg config.Config, reg *lang.Registry, host *plugin.Host) int {
	if len(cfg.Files) == 0 {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, buffer.MaxNonRegularBytes))
		if err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		buf, language := prepareTextOrHex("stdin", buffer.FromBytes("stdin", raw), reg)
		return emitBuffer(buf, language, cfg, host)
	}

	multi := len(cfg.Files) > 1
	env := plugin.InspectEnv{Cfg: cfg, Reg: reg, Host: host}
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

		target := plugin.Target{
			Name:     path,
			DiskPath: path,
			Head:     head,
			Size:     fi.Size(),
			Regular:  fi.Mode().IsRegular(),
		}
		if handled, err := host.RenderCat(os.Stdout, target, env); handled {
			if err != nil {
				fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
				return 1
			}
			continue
		}

		buf, err := buffer.OpenFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "filelens: %v\n", err)
			return 1
		}
		viewBuf, language := prepareTextOrHex(buf.Name(), buf, reg)
		code := emitBuffer(viewBuf, language, cfg, host)
		_ = buf.Close()
		if code != 0 {
			return code
		}
	}
	return 0
}

func emitBuffer(buf *buffer.Buffer, language lang.Language, cfg config.Config, host *plugin.Host) int {
	if err := builtins.EmitBuffer(os.Stdout, buf, language, cfg, host); err != nil {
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
