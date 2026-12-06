---
id: modular-languages
title: Modular Language Engine
type: concept
lifecycle: current
description: "Registry-based language architecture, checkpoint cache, capability interfaces, and built-in format modules."
sources:
  - file: internal/lang/lang.go
  - file: internal/lang/all/all.go
  - file: internal/lang/markdown/mermaid.go
tags:
  - architecture
  - syntax
  - languages
related:
  - pager-and-buffer
  - raw-term-and-custom-lexers
---
# Modular Language Engine

## Core and Optional Interfaces

Each supported text format lives in its own package under `internal/lang/<name>` and registers explicitly in `internal/lang/all/all.go`. No package uses `init()` side effects.

- **`lang.Language`** (required): Provides `Name()`, `Match(filename, firstLine)`, and `LexLine(line, state, dst)`.
- **`lang.LinkFinder`** (optional): Extracts navigable links from a line (`markdown`, `html`, `golang`, `m3u`).
- **`lang.Transformer`** (optional): Provides an interactive key toggle to transform the view in memory (`json` `p` pretty-print, `csv` `t` table align, `env` `S` secret mask, `markdown` `v` Mermaid diagrams, `nfo` `c` CP437 decode).

## Checkpoint Cache

`lang.Cache` stores the multiline lexer `State` every 512 lines (`CheckpointInterval`). When a user jumps to line 100,000, the pager scans at most 512 lines from the nearest checkpoint.

## Built-In Language Modules

1. `golang` — Go keywords, built-in types, raw strings, block comments, and `go.mod`/`$GOROOT` import links.
2. `json` — Distinct key and value colors, numbers, booleans, and `p` pretty-print for JSON and JSONL.
3. `markdown` — Headings, links, code fences, `#heading` anchors, and `v` pure-Go Unicode Mermaid renderer (`flowchart`/`graph` TD/LR and `sequenceDiagram`).
4. `html` — Tags, attributes, entities, multiline comments, and `href`/`src` links.
5. `csv` — Rainbow column colors (respecting quoted fields) and `t` padded table alignment.
6. `makefile` — Targets, directives, `$(VAR)` expansions, and recipes.
7. `dockerfile` — Instructions, `AS` stages, `--flags`, `$VAR`, and `\` continuations.
8. `env` — `.env`, `.properties`, `.ini`, and `.conf` files with `S` / `--mask-secrets` value masking.
9. `m3u` — `#EXTM3U`/`#EXTINF` playlists with `LinkFinder` track navigation.
10. `srt` — SubRip cue numbers, `-->` timestamps, and inline tags.
11. `nfo` — Release info keys, box art, and `c` DOS CP437-to-UTF-8 conversion.
12. `letlang` — `.let` and `.lrc` bracketed timestamps, headers, and comments.

## How to Add a New Language

1. Create `internal/lang/<name>/<name>.go` implementing `lang.Language`.
2. Add `lang.LinkFinder` or `lang.Transformer` if the format needs links or view toggles.
3. Register the module in `internal/lang/all/all.go`.
4. Add unit tests in `internal/lang/all/all_test.go` or a package-local `*_test.go` file.
5. Update [supported-files.md](supported-files.md).
