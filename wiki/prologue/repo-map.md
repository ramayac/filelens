---
id: repo-map
title: Repo Map
type: concept
lifecycle: current
description: "Overview of the FileLens repository layout, modules, and build commands."
sources:
  - file: cmd/filelens/main.go
  - file: internal/plugin/host.go
  - file: Makefile
  - file: go.mod
tags:
  - architecture
  - overview
---
# Repo Map

## Purpose

FileLens (`fl`) is a fast, read-only terminal file viewer and inspector written in Go. Release binaries target 64-bit Linux and macOS (`amd64`).

## High-Signal Areas

- `cmd/filelens/main.go` & `cmd/filelens/interactive.go` — CLI entry point, 12-factor config loading, non-interactive dispatch (`-m`/`--cat`), and flat interactive navigation loop with unified `nav.BrowseAction`.
- `internal/config/` — Pure `Parse(args, getenv)` config parser and `FuzzParseArgs` fuzz test.
- `internal/buffer/` — File and stream storage with 4 MiB `mmap` threshold, `[]int64` line index, transparent `.gz`, and device safety checks.
- `internal/term/` — Raw terminal setup, single shared `tty.Keys()` reader, 64 KiB buffered ANSI renderer, word-boundary wrapping (`WordWrapRanges`), and `rivo/uniseg` width slicing.
- `internal/pager/` — Interactive text viewport, word wrap (`w` / `[wrap]`), smartcase search, line filter, and `fsnotify` live reload.
- `internal/guard/` — Soft heap memory cap (`FILELENS_MEM_LIMIT`), transformer size caps, and `--debug` stall watchdog.
- `internal/plugin/` & `internal/plugin/builtins/` — In-process `PluginHost`, opt-in capability hooks (`InspectorPlugin`, `TransformPlugin`, `ViewerActionPlugin`, `MetaEnricherPlugin`), atomic `0600` `~/.config/filelens/config.json` persistence, and the `P` Plugins & Mods drawer.
- `internal/epub/` — Zero-dependency pure-Go EPUB reader (OPF metadata, spine chapters, XHTML-to-Markdown, and cover art).
- `internal/lang/` — Modular language interfaces (`Language`, `LinkFinder`, `Transformer`), 512-line checkpoint cache, themes, and 12 language packages.
- `internal/nav/` — Back and forward history stack and Markdown, HTML, M3U, and Go import link resolver.
- `internal/fsnav/` — Read-only Browse Mode (`-b` / `--browse`) for sibling stepping and directory browsing.
- `internal/archive/` — Read-only `.zip` and ISO 9660 (`.iso`) browsers with in-memory preview.
- `internal/image/` — Kitty Graphics Protocol and 24-bit TrueColor half-block (`▀`) image viewer with lazy metadata loading and in-memory overlay toggle hooks.
- `internal/heic/` — Pure-Go ISOBMFF HEIC/HEIF metadata & EXIF parser with optional `heif-convert`/`heif-dec`/`sips` pixel preview.
- `internal/graph/` — Read-only `--graph` directory tree JSON builder with bounded UTF-8 peeks, symlink loop protection, and optional `-m` metadata enrichment.
- `internal/ocr/` — Optional `picgrep`-backed local ONNX OCR runner, reading-order line grouping, `@region` anchors, and emerald bounding-box renderer.
- `internal/audio/` — Pure-Go MP3 and FLAC tag, stream info, and embedded cover-art viewer.
- `internal/pdf/` — Pure-Go PDF text and metadata extractor (`internal/pdf/gopdf`) with loop guards and optional `pdftoppm`/`mutool` visual page mode.
- `internal/torrent/` — Pure-Go BitTorrent Bencode parser and SHA-1 InfoHash calculator.
- `internal/meta/` — Unified `-m` / `--json` metadata extractor (JPEG EXIF, PNG chunks, audio, archives, torrents, text).
- `internal/hex/` — Canonical 16-byte hex and ASCII dump formatter for binary files.
- `internal/upgrade/` — Fail-closed self-upgrade with SHA-256 verification, downgrade guard, and atomic swap.
- `test/e2e/` — Real-binary pseudo-terminal (PTY) end-to-end tests.
- `.github/workflows/` — SHA-pinned CI (`ci.yml`), scheduled + manual parser fuzzing (`fuzz.yml`), and hardened release with `fuzz-gate` (`release.yml`).

## Generated Artifacts

- `filelens` and `fl` symlink (built by `make build`, ignored by git).
- `dist/` (release archives and `checksums.txt`, created by GoReleaser).
- `man/filelens.1.gz` (compressed man page, created by `make man`).

## Build and Run Path

```bash
make build      # Build static CGO_ENABLED=0 binary and fl symlink
make test       # Run all unit, snapshot, and PTY E2E tests
make lint       # Run go vet, gofmt, and wiki-engine lint checks
make vuln       # Run govulncheck vulnerability scan
make fuzz       # Run CLI and parser fuzz targets (15s each)
```

## Related

- [architectures/pager-and-buffer.md](../architectures/pager-and-buffer.md) — Core buffer, terminal, and pager design.
- [architectures/modular-languages.md](../architectures/modular-languages.md) — Language modules and highlighting engine.
- [architectures/inspectors-and-navigation.md](../architectures/inspectors-and-navigation.md) — Archives, media, metadata, and Browse Mode.
- [architectures/security-and-self-upgrade.md](../architectures/security-and-self-upgrade.md) — Safety guards and fail-closed self-upgrade.
- [incidents/lessons-learned.md](../incidents/lessons-learned.md) — Engineering incidents and resolved root causes.
- [operations/release-and-testing.md](../operations/release-and-testing.md) — Testing and release procedures.
