---
id: raw-term-and-custom-lexers
title: Raw Terminal Layer and Custom Zero-Alloc Lexers
type: decision
status: accepted
lifecycle: current
description: "Why FileLens uses golang.org/x/term and custom modular lexers instead of Bubbletea and Chroma."
sources:
  - file: go.mod
  - file: internal/term/term.go
  - file: internal/lang/lang.go
tags:
  - decision
  - performance
  - architecture
related:
  - pager-and-buffer
  - modular-languages
---
# Raw Terminal Layer and Custom Zero-Alloc Lexers

## Context

FileLens must start in less than 5 ms, stay near 4 MiB as a static `CGO_ENABLED=0` binary, and render Kitty Graphics Protocol image sequences cleanly without fighting a cell-grid TUI framework.

## Decision

1. Use `golang.org/x/term`, `golang.org/x/sys/unix`, and `github.com/rivo/uniseg` with a direct 64 KiB buffered ANSI renderer instead of Bubbletea, Lipgloss, or tcell.
2. Write modular per-line byte-span lexers (`internal/lang/<name>`) with a 512-line state checkpoint cache instead of pulling in Chroma.
3. Use Go's standard `flag` package instead of Cobra.

## Alternatives Considered

- **Bubbletea + Lipgloss + Chroma + Cobra**: Faster initial scaffolding, but increases static binary size to 12–20 MiB, slows startup, adds regex overhead on long lines, and conflicts with raw Kitty image escape sequences.

## Consequences

- Static stripped binary stays ~4.1 MiB with ~4.2 MiB peak RSS when viewing typical Go files.
- Each language module can expose developer-specific features (`LinkFinder`, `Transformer`) with zero third-party dependencies.
- Terminal input decoding and layout must be maintained directly in `internal/term` and covered by unit and PTY E2E tests.
