# AGENTS.md — FileLens (`fl`)

Guidance for AI coding agents and contributors working on **FileLens** (`filelens`, shortcut `fl`).

## Project Overview

FileLens is a fast, tiny, strictly **read-only** Go terminal file viewer (`less` replacement) with:
- Zero-copy `mmap` file viewing, streaming stdin, transparent `.gz`, and non-blocking `G` live reload (`fsnotify`).
- Modular syntax highlighting (`internal/lang/<name>`), link & Go-import navigation (`internal/nav`), grapheme-safe emoji/CJK rendering (`rivo/uniseg`), and ESC sanitization.
- Read-only `.zip` and ISO 9660 (`.iso`) inspection with in-memory drill-down (`internal/archive`, capped at 100,000 entries and 32 MiB per previewed entry).
- Pure-Go EPUB book reader (`internal/epub`) with OPF metadata, spine chapters, XHTML-to-Markdown rendering, automatic word wrap, and `v` cover art view.
- Pure-Go PDF text/metadata extractor (`internal/pdf` + `internal/pdf/gopdf`) with loop guards and optional `pdftoppm`/`mutool` visual pages.
- Tiered terminal image viewer (Kitty Graphics Protocol + 24-bit TrueColor half-block `▀`, `z` scale modes, `100` MP pixel-bomb guard, lazy metadata) (`internal/image`), pure-Go ISOBMFF HEIC metadata + optional external preview (`internal/heic`), and optional `picgrep`-backed OCR text & bounding-box overlay (`internal/ocr`).
- Pure-Go MP3 (ID3v1/v2 + MPEG) and FLAC (`STREAMINFO`/`VORBIS_COMMENT`/`PICTURE`) tag + cover-art viewer (`internal/audio`).
- Unified `-m` / `--meta` (+ `--json`) metadata mode across EPUB, PDF, audio, images (EXIF/HEIC/PNG chunks), zip/ISO archives, torrents, and text/code (`internal/meta`), plus read-only `--graph` directory tree JSON (`internal/graph`).
- Runtime CPU/RAM/loop safeguards (`internal/guard`: `FILELENS_MEM_LIMIT`, `16 MiB` transform cap, `--debug` stall watchdog).

## Standard Commands (Makefile)

Always prefer `make` targets for consistency:

- `make build` — Build stripped static binary (`CGO_ENABLED=0`) + local `fl` symlink.
- `make test` — Run all unit, snapshot, and real-binary PTY E2E tests.
- `make test-unit` — Fast unit & deterministic `80x24` renderer snapshot tests (`./internal/...`).
- `make test-e2e` — Real-binary PTY end-to-end tests (`./test/e2e/...`).
- `make fuzz` — Run CLI and parser fuzz targets (15s each).
- `make lint` — Run `go vet ./...`, check `gofmt`, and run `wiki-engine lint`.
- `make vuln` — Run `govulncheck ./...`.
- `make bench` — Run `-benchmem` benchmarks on hot paths.

## Architecture & Directory Map

```text
cmd/filelens/
  main.go                  # Entry point, 12-factor config, -m / --cat dispatch
  interactive.go           # Flat interactive navigation loop, unified BrowseAction & in-memory viewer
internal/
  config/                  # Pure Parse(args, getenv) + FuzzParseArgs (NO_COLOR, FILELENS_*)
  buffer/                  # Read-only mmap, []int64 line-offset index, async stdin, .gz
  term/                    # Raw mode, single shared tty.Keys() reader, ANSI Screen, word wrap, uniseg
  pager/                   # Viewport, scrolling, word wrap, smartcase search, filter, live reload
  guard/                   # Soft heap cap (FILELENS_MEM_LIMIT), transform cap, --debug stall watchdog
  plugin/                  # In-process PluginHost, XDG config.json (0600), and 'P' Plugins drawer
    builtins/              # Built-in Inspector, CatOverride, Transform, ViewerAction, and MetaEnricher plugins
  epub/                    # Zero-dep pure-Go EPUB reader (OPF, XHTML-to-Markdown, cover art)
  pdf/                     # Pure-Go PDF parser (internal/pdf/gopdf) + poppler/mupdf visual pages
  lang/                    # Language / LinkFinder / Transformer interfaces, Theme, Cache, Registry
    golang/ json/ markdown/ html/ csv/ makefile/ dockerfile/ env/
    m3u/ srt/ nfo/ letlang/
    all/                   # Explicit language registry (no init() side effects)
  torrent/                 # Zero-dep BitTorrent (.torrent) Bencode parser & summary
  nav/                     # Back/forward history stack + MD/HTML/Go import link resolver
  fsnav/                   # Read-only Browse Mode (-b/--browse): sibling stepping & dir TUI
  upgrade/                 # Fail-closed self-upgrade (SHA-256 + gh attestation + downgrade guard)
  archive/                 # Read-only archive/zip Central Directory inspector + drill-down
  image/                   # Kitty Graphics + 24-bit TrueColor half-block renderer
  heic/                    # Pure-Go ISOBMFF HEIC/HEIF metadata & EXIF parser + optional preview
  graph/                   # Read-only --graph directory JSON builder with bounded UTF-8 peeks
  ocr/                     # Optional picgrep-backed local ONNX OCR, @region tags & box overlay
  audio/                   # Zero-dep MP3 & FLAC header/tag/cover-art parsers
  meta/                    # Unified metadata extractor (EXIF, PNG, audio, zip, text) + JSON/table
  hex/                     # Canonical hex + ASCII dump fallback for binary files
test/e2e/                  # Real-binary PTY end-to-end scenarios (creack/pty, test-only)
```

## How to Add a New Language Module

1. Create `internal/lang/<name>/<name>.go` implementing `lang.Language`:
   - `Name() string`
   - `Match(filename string, firstLine []byte) bool`
   - `LexLine(line []byte, state lang.State, dst []lang.Span) ([]lang.Span, lang.State)`
2. Optionally implement `lang.LinkFinder` (for navigable links) and/or `lang.Transformer` (for on-the-fly view toggles like JSON `p`, CSV `t`, `.env` `S`).
3. Register it explicitly in `internal/lang/all/all.go`.
4. Add unit tests in `internal/lang/all/all_test.go` (or package-local `*_test.go`) covering multiline state transitions and edge cases.

## Core Invariants & Engineering Rules

- **Strictly read-only on target files & DoS-hardened**: Never write, extract, or mutate inspected user files on disk (only explicit `P` Plugins drawer toggles write `0600` `~/.config/filelens/config.json`). Reject device nodes (`/dev/zero`, `/dev/urandom`, except `/dev/null`), sockets, and directories; cap gzip decompression at 64 MiB and archive listings at 100,000 entries.
- **12-Factor CLI + XDG Plugin Config**: Configuration resolves with precedence `defaults < ~/.config/filelens/config.json < env vars (NO_COLOR, TERM, XDG_CONFIG_HOME, FILELENS_*) < CLI flags`. Diagnostics/errors go to `stderr` only; `stdout` is strictly for rendered/piped output.
- **Single TTY key reader**: Never call `tty.In().Read()` directly from views — always consume `tty.Keys()` so nested views (pager ↔ link ↔ zip ↔ image) never race over stdin.
- **Kitty / Ghostty Graphics Protocol**: Always include `q=2` (quiet) in Kitty sequences, clear placements with `KittyClearSeq` (`\x1b_Ga=d,d=A,q=2\x1b\\`) on redraw and `defer` exit, and swallow APC/DCS/OSC terminal responses in `term.ParseKey`. Use `Home` (not `Alt+Up`) for back/parent navigation on macOS Ghostty.
- **Keep the binary tiny and CGO-free**: Avoid heavy frameworks (no Chroma, Bubbletea, Cobra, or CGO). Prefer stdlib + zero-dependency pure-Go parsers.
- **Supply-chain hygiene**: Every GitHub Action in `.github/workflows/` MUST be pinned to a full 40-character commit SHA with least-privilege `permissions:`.
- **Testing requirement**: Every new feature or bug fix must include unit tests, and any interactive flow change must be covered by `test/e2e/e2e_test.go`.

<!-- wiki-engine:shim:v2 -->
# AI Agent Instructions

This project uses a structured wiki for all documentation and agent context.

Start here: **[wiki/index.md](wiki/index.md)**

The wiki covers architecture, conventions, active phases, and the project change log.
To update or query the wiki, use the tool-specific workflows in
`.github/prompts/` (GitHub Copilot) or `.claude/commands/` (Claude Code).
<!-- /wiki-engine:shim -->
