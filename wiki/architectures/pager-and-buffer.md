---
id: pager-and-buffer
title: Pager, Buffer, and Terminal Engine
type: concept
lifecycle: current
description: "How FileLens loads files, indexes lines, handles terminal input, and renders frames without flicker."
sources:
  - file: internal/buffer/buffer.go
  - file: internal/buffer/stress_test.go
  - file: internal/lang/lang.go
  - file: internal/term/term.go
  - file: internal/term/keys.go
  - file: internal/pager/pager.go
  - file: internal/pager/render.go
tags:
  - architecture
  - performance
  - terminal
related:
  - modular-languages
  - raw-term-and-custom-lexers
  - lessons-learned
---
# Pager, Buffer, and Terminal Engine

## File Loading and Line Index

FileLens never splits a file into `[]string`. Instead, `internal/buffer` stores raw bytes and builds a flat `[]int64` slice of newline offsets with `bytes.IndexByte`. Random access to any line runs in $O(1)$ time with zero per-line string allocations.

- **Small regular files (< 4 MiB)**: Read directly into memory. This prevents Linux `SIGBUS` crashes when another process truncates a small file in place.
- **Large regular files (≥ 4 MiB)**: Mapped read-only with `unix.Mmap` (`PROT_READ`, `MAP_PRIVATE`).
- **Sparse line index (> 64 MiB)**: Files above `64 MiB` (`SparseIndexThreshold`) store one byte offset per `64` lines (`SparseStride`). This reduces index RAM by `64x` while `Line(i)` scans at most `63` newlines from the nearest checkpoint.
- **Instant-open background indexing**: On `mmap` files, FileLens indexes the first `4 MiB` (`InitialSyncIndexBytes`) before the first frame so line 1 renders in under `1 ms`. A cancellable background goroutine indexes the rest in `16 MiB` chunks and stops immediately on `Close()` or `Reload()` so idle CPU returns to `0%`.
- **Gzip files**: Magic bytes `0x1f 0x8b` trigger transparent decompression capped at 64 MiB.
- **Piped stdin**: A background goroutine streams chunks into the buffer while the pager renders immediately. While streaming is active (`!b.done`), `Buffer.Line(i)` returns a copied slice to prevent concurrent slice aliasing.

## Terminal Layer and Input Handling

`internal/term` manages raw mode with `golang.org/x/term` and reopens `/dev/tty` when stdin is a pipe.

- **Single key reader**: `OpenTTY` starts one `readKeys()` goroutine that pushes decoded `KeyEvent` values into `tty.Keys()`. All interactive views read from this shared channel so nested views never compete on stdin.
- **Synchronized frames**: `Screen` writes each frame into a 64 KiB buffer wrapped in Synchronized Output (`\x1b[?2026h` ... `\x1b[?2026l`) and flushes once.
- **Grapheme and ANSI width**: `SliceColsRange` uses `github.com/rivo/uniseg` to measure CJK characters, flags, and ZWJ emojis accurately while skipping CSI SGR color sequences (`\x1b[...m`).
- **ESC sanitization**: Untrusted control bytes are escaped as `^[` by default. Passing `-R` allows SGR color codes through while blocking cursor or title escape sequences.

## Viewport, Wrap, Search, and Live Reload

- **Span projection**: `writeHighlightedSlice` projects full-line syntax spans onto the visible byte range using a reused viewport-sized `kindBuf`. Long lines inside multiline comments keep their colors without allocating per full line length.
- **Bounded cold syntax jumps**: `lang.Cache.StateAt` caps a cold lexer jump at `50,000` lines (`maxColdLexLines`). On larger jumps, it starts `512` lines before the target line so jumping to the bottom of a multi-GB file stays fast.
- **Soft-wrap (`-w` / `w`)**: Wraps long lines across terminal rows with aligned continuation gutters.
- **Smartcase search (`/`) and filter (`f`)**: Lowercase patterns ignore case; patterns with uppercase letters match exact case.
- **Non-blocking live reload (`G`)**: `fsnotify` watches the file and re-arms on atomic rename/save. When parked at the bottom (`G`), new lines follow automatically while the keyboard stays responsive.
