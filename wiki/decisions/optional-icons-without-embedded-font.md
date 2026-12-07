---
id: optional-icons-without-embedded-font
title: Optional Icon Modes Without Embedding a Nerd Font
type: decision
status: accepted
lifecycle: current
description: "Why FileLens supports --icons=auto|nerd|unicode|none without embedding a .ttf font in the binary."
sources:
  - file: internal/term/icons.go
  - file: internal/config/config.go
  - file: internal/fsnav/fsnav.go
  - file: internal/archive/zip.go
  - file: internal/pager/pager.go
tags:
  - decision
  - ui
  - icons
related:
  - raw-term-and-custom-lexers
  - inspectors-and-navigation
---
# Optional Icon Modes Without Embedding a Nerd Font

## Context

File and folder icons make large directories and archives much faster to scan. Nerd Fonts provide crisp 1-cell per-language logos (`Go`, `Python`, `Java`, `TypeScript`, `Docker`, `Nix`, `PDF`, `EPUB`) and rounded Powerline status pills (`U+E0B6` / `U+E0B4`).

We evaluated embedding `SymbolsNerdFontMono-Regular.ttf` (~2.14 MB full, or ~25–50 KB subsetted) inside the Go binary via `//go:embed`.

## Decision

1. **Do not embed a `.ttf` font in the binary.**
   - Terminal emulators render fonts through the host OS font stack (`fontconfig` on Linux, CoreText on macOS). There is no terminal escape sequence for a CLI to load an embedded `.ttf` at runtime.
   - Extracting a font to `~/.local/share/fonts/` or `~/Library/Fonts/` would violate FileLens's strictly read-only invariant and still require restarting the terminal.
2. **Provide `--icons=auto|nerd|unicode|none` (and `FILELENS_ICONS`) with zero binary bloat.**
   - `auto` (default) selects `nerd` on **Ghostty** (which bundles Nerd Font Symbols natively), **Kitty**, and **WezTerm**; selects `unicode` on other color terminals (such as Konsole or Terminal.app); and selects `none` when `NO_COLOR` or `--no-color` is set.
   - Users on other terminals who install `Symbols Nerd Font` can set `FILELENS_ICONS=nerd`.
3. **Gate rounded Powerline status pills on `nerd` mode.**
   - `internal/pager/pager.go` only emits `U+E0B6`/`U+E0B4` rounded caps when resolved icon mode is `nerd`, so plain terminals never show broken boxes.

## Consequences

- Binary size stays lean at `~8.9 MB` with zero new dependencies.
- Ghostty, Kitty, and WezTerm users get Nerd Font icons and rounded status pills out of the box.
- Every other terminal gets clean Unicode icons or pure text with zero missing-glyph boxes.
