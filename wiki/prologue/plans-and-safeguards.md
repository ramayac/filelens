---
id: plans-and-safeguards
title: Plans and Resource Safeguards
type: concept
lifecycle: current
description: "Implemented CPU, RAM, pixel-bomb, HEIC, fuzzing, and loop safeguards plus planned custom themes."
sources:
  - file: internal/guard/guard.go
  - file: internal/buffer/buffer.go
  - file: internal/buffer/stress_test.go
  - file: internal/fsnav/fsnav.go
  - file: internal/fsnav/stress_test.go
  - file: internal/image/image.go
  - file: internal/heic/heic.go
  - file: internal/graph/graph.go
  - file: internal/ocr/ocr.go
  - file: internal/pdf/pdf.go
  - file: internal/pdf/gopdf/ps.go
  - file: internal/epub/epub.go
  - file: test/e2e/idle_cpu_test.go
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
- **Subprocess timeouts and bounded pipes (`internal/pdf/pdf.go`, `internal/ocr/ocr.go`):** PDF helper tools (`pdfinfo`, `pdftotext`, `pdftoppm`, `mutool`) run with a 10-second `exec.CommandContext` timeout. `picgrep` OCR runs with `--no-auto-install`, a 20-second timeout, and concurrent bounded stdout (`8 MiB`) and stderr (`64 KiB`) pipe draining.
- **PDF lexer and interpreter loop guards (`internal/pdf/gopdf/`):** `buffer.reload()` marks `eof = true` on any zero-byte read error, and `Interpret` stops after `2,000,000` tokens (`maxInterpretTokens`).
- **Archive, stream, and book caps:** `64 MiB` for `.gz` and FIFO reads, `100,000` entries for directories and archives, `32 MiB` for zip entry previews and EPUB text, `500` chapters for EPUBs, `500` pages for PDF text, and `1 MiB` for hex dumps.
- **Sparse line index and instant open (`internal/buffer/buffer.go`):** Files above `64 MiB` use a `64`-line stride index (`64x` less RAM). `mmap` files index the first `4 MiB` synchronously and finish the rest in a cancellable background goroutine.
- **Bounded cold syntax jumps (`internal/lang/lang.go`):** `Cache.StateAt` caps cold scans at `50,000` lines and falls back to `targetLine - 512`.
- **Lazy directory `stat` (`internal/fsnav/fsnav.go`):** `Siblings()` makes zero `stat` calls, and `ListDir` defers `stat` on directories with more than `1,000` entries until rows render.

## Verified Stress Benchmarks and Idle CPU

| Scenario | Test / Benchmark | Measured Result |
| --- | --- | --- |
| 20,000 files in one directory (`ListDir`) | `internal/fsnav/stress_test.go` | `17.7 ms` (lazy `stat`) |
| 20,000 files sibling step (`StepSibling`) | `internal/fsnav/stress_test.go` | `16.5 ms` (zero `stat`) |
| 50,000 lines sparse vs. dense parity | `internal/buffer/stress_test.go` | `6 KB` vs. `390 KB` (`64x` smaller), exact byte match |
| 66 MiB file (`1,081,344` lines) open | `internal/buffer/stress_test.go` | `0.82 ms` instant open, `21.6 ms` full background index, `132 KB` index |
| 100 MiB sparse index throughput | `BenchmarkSparseIndex100MB` | `4,445 MB/s` (`23.0 ms`), `881 KB` allocated (`22 allocs/op`) |
| Idle pager CPU after render | `test/e2e/idle_cpu_test.go` | `0` CPU ticks (`0%` CPU) over `1 s` idle window |

## Planned Feature: Centralized Custom Themes

All syntax colors and bar styles already flow through `lang.Theme` in `internal/lang/lang.go` (`--theme dark|light` and `FILELENS_THEME`). To make theming easy to customize in a later release:

1. **Extend `lang.Theme`** with centralized UI chrome slots (status bar accent pill, overlay border, directory permissions, file-type colors) so every view reads from one theme struct.
2. **Add built-in palettes** (for example `catppuccin`, `tokyonight`, `nord`, `gruvbox`) selectable via `--theme` or `FILELENS_THEME`.
3. **Optional user override file** (`$XDG_CONFIG_HOME/filelens/theme.conf` or `FILELENS_THEME_FILE`) parsed with a tiny zero-dependency `key = value` reader so users can override any token or UI color without rebuilding.

## Implemented: HEIC Image Reader & Expanded Parser Fuzzing

- **HEIC metadata + optional preview (`internal/heic/heic.go`):** Pure-Go ISOBMFF `ftyp`/`meta`/`ispe`/`irot`/`iinf`/`iloc` EXIF parser feeds `-m` / `--json` with zero CGO. Interactive viewing decodes pixels via `heif-convert`, `heif-dec`, or `sips` when available, and falls back cleanly to a metadata card otherwise.
- **Parser fuzzing (`Makefile`, `.github/workflows/fuzz.yml`, `.github/workflows/release.yml`):** Fuzz targets cover `config.Parse`, `pdf.Parse`, `epub.Parse`, `archive.FromBytes`, `torrent.Parse`, `ocr` JSON parsing, and `heic.Parse`. `fuzz.yml` runs on a monthly schedule (plus manual dispatch), and `release.yml` runs a `fuzz-gate` before publishing.
