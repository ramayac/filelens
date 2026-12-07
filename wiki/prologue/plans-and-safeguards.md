---
id: plans-and-safeguards
title: Plans and Resource Safeguards
type: concept
lifecycle: current
description: "Implemented CPU, RAM, pixel-bomb, and loop safeguards plus planned HEIC image reader design."
sources:
  - file: internal/guard/guard.go
  - file: internal/image/image.go
  - file: internal/pdf/pdf.go
  - file: internal/pdf/gopdf/ps.go
  - file: internal/epub/epub.go
tags:
  - plans
  - security
  - performance
related:
  - security-and-self-upgrade
  - inspectors-and-navigation
  - supported-files
---
# Plans and Resource Safeguards

## Implemented Resource and Loop Safeguards

FileLens enforces strict bounds to prevent infinite loops, high CPU usage, and memory exhaustion:

- **Soft heap target (`internal/guard/guard.go`):** `ApplyMemoryLimit` sets `runtime/debug.SetMemoryLimit` to `512 MiB` by default (configurable via `FILELENS_MEM_LIMIT` in MiB; `0` disables).
- **Stall watchdog (`internal/guard/guard.go`):** When `--debug` is active, `WatchOperation` monitors long parses (`pdf.Parse`, `epub.Parse`). If an operation exceeds 5 seconds, it logs `runtime/metrics` CPU/heap readings and goroutine stacks to `stderr`.
- **Image pixel-bomb guard (`internal/image/image.go`):** `DecodeSafe` checks dimensions with `image.DecodeConfig` before `image.Decode` and rejects images above `100` megapixels (`MaxImagePixels`).
- **Transformer size cap (`internal/guard/guard.go`):** Full-buffer formatters (such as JSON pretty-print and CSV tables) skip buffers larger than `16 MiB` (`MaxTransformBytes`).
- **Subprocess timeouts (`internal/pdf/pdf.go`):** External tools (`pdfinfo`, `pdftotext`, `pdftoppm`, `mutool`) run with a 10-second `exec.CommandContext` timeout.
- **PDF lexer and interpreter loop guards (`internal/pdf/gopdf/`):** `buffer.reload()` marks `eof = true` on any zero-byte read error, and `Interpret` stops after `2,000,000` tokens (`maxInterpretTokens`).
- **Archive, stream, and book caps:** `64 MiB` for `.gz` and FIFO reads, `100,000` entries for directories and archives, `32 MiB` for zip entry previews and EPUB text, `500` chapters for EPUBs, `500` pages for PDF text, and `1 MiB` for hex dumps.

## Planned Feature: Centralized Custom Themes

All syntax colors and bar styles already flow through `lang.Theme` in `internal/lang/lang.go` (`--theme dark|light` and `FILELENS_THEME`). To make theming easy to customize in a later release:

1. **Extend `lang.Theme`** with centralized UI chrome slots (status bar accent pill, overlay border, directory permissions, file-type colors) so every view reads from one theme struct.
2. **Add built-in palettes** (for example `catppuccin`, `tokyonight`, `nord`, `gruvbox`) selectable via `--theme` or `FILELENS_THEME`.
3. **Optional user override file** (`$XDG_CONFIG_HOME/filelens/theme.conf` or `FILELENS_THEME_FILE`) parsed with a tiny zero-dependency `key = value` reader so users can override any token or UI color without rebuilding.

## Planned Feature: HEIC Image Reader

`.heic` files use the ISO Base Media container (`ftyp` box) with H.265 (HEVC) tiles and EXIF metadata. To keep `CGO_ENABLED=0` static binaries small, two options are under consideration:

1. **Option A — Pure-Go Decoder:** Use a pure-Go HEIF/HEVC package (such as `github.com/gen2brain/heic` or `github.com/go-images/heif`) registered with `image.Decode`. Works everywhere with no external tools, at the cost of a larger binary.
2. **Option B — Pure-Go Metadata + External Pixel Tool (Recommended):** Parse `ftyp`/`meta`/`ispe`/`Exif` boxes in pure Go for `-m` and `--json`, and decode pixels via `sips` (built into macOS) or `heif-convert`/`heif-dec` (`libheif-examples` on Linux).

## Planned Testing Hardening

- Expand `.github/workflows/fuzz.yml` beyond `FuzzParseArgs` to fuzz `pdf.Parse`, `epub.Parse`, `meta.Extract`, `archive.FromBytes`, and `csv.Transform` so hangs and panics are caught before release.
