---
id: folder-graph-json
title: Folder Graph JSON Output
type: concept
lifecycle: current
created: "2026-12-07"
updated: "2027-01-01"
description: "One-shot read-only directory graph JSON output with files, subfolders, metadata, and bounded UTF-8 peeks for AI agents."
sources:
  - file: internal/graph/graph.go
  - file: internal/meta/meta.go
  - file: internal/config/config.go
  - file: cmd/filelens/main.go
tags:
  - json
  - agent
  - navigation
related:
  - inspectors-and-navigation
  - plans-and-safeguards
  - security-and-self-upgrade
---
# Folder Graph JSON Output

## Goal

`fl --graph` gives AI agents and scripts a single non-interactive command that returns a bounded JSON graph of a directory. One call returns subfolders, files, symlinks, optional metadata, and optional bounded UTF-8 content peeks without opening a TUI or running multiple shell commands.

## CLI Interface

All flags follow 12-factor conventions (CLI flag + `FILELENS_*` environment variable):

| Flag | Env Var | Default | Purpose |
| --- | --- | --- | --- |
| `--graph` | `FILELENS_GRAPH` | `false` | Emit directory graph as JSON to `stdout` and exit. |
| `--depth N` | `FILELENS_GRAPH_DEPTH` | `4` | Maximum directory depth (`0` = unlimited up to node cap). |
| `--peek N` | `FILELENS_GRAPH_PEEK` | `0` | Include up to `N` leading lines of UTF-8 text per text file. |
| `--peek-bytes N` | `FILELENS_GRAPH_PEEK_BYTES` | `2048` | Hard byte limit per file peek. |
| `-m` / `--meta` | — | `false` | Enrich file nodes with `internal/meta.ExtractWithOptions` (`format`, `properties`, `tags`). |
| `-a` / `--all` | — | `false` | Include hidden dotfiles and dot-directories. |
| `--max-nodes N` | `FILELENS_GRAPH_MAX_NODES` | `10000` | Stop walking after `N` nodes and set `truncated: true`. |
| `--max-bytes N` | `FILELENS_GRAPH_MAX_BYTES` | `16777216` | Hard cap on total embedded peek bytes (`16 MiB`). |

Example invocations:

```bash
fl --graph ./src
fl --graph --depth 3 --peek 15 ./docs
fl --graph -m --depth 2 ./assets
```

## JSON Schema

The output is a single JSON object (`schema_version: 1`) with a recursive root `node` and an optional `edges` array for symlinks:

- `id`: Slash-normalized path relative to `root` (`"."` for the root node).
- `name`: Base file or folder name.
- `kind`: `"dir"`, `"file"`, or `"symlink"`.
- `size`, `mode`, `mod_time`: Standard POSIX metadata from `os.DirEntry.Info()`.
- `format`: Fast extension/name match from `internal/lang` (zero file reads required).
- `meta`: Present only when `-m` / `--meta` is set; reuses `internal/meta.ExtractWithOptions`.
- `peek` & `peek_truncated`: Present only when `--peek > 0` on valid UTF-8 text files; binary files are skipped automatically.
- `target` & `broken`: Present on `"symlink"` nodes alongside corresponding `edges` entries.
- `children` & `children_truncated`: Present on `"dir"` nodes; `children_truncated: true` marks directories stopped by `--depth` or `--max-nodes`.

## Safety and Performance Guarantees

1. **Strictly read-only**: Never modifies files or follows directory symlinks during traversal.
2. **Loop protection**: Records symlinks as `"symlink"` nodes and edges without descending into them, and tracks visited `(dev, ino)` pairs on Unix.
3. **Unsafe node guard**: Skips FIFOs, sockets, and device files via `buffer.ValidatePathMode` and increments `stats.skipped`.
4. **Fast default scan**: Without `-m` or `--peek`, walking reads only directory entries and metadata (zero file content reads).
5. **Bounded memory and output**: Respects `FILELENS_MEM_LIMIT` (`internal/guard`), `--max-nodes`, `--peek-bytes`, and `--max-bytes`.
6. **Deterministic ordering**: Directories first, then files, sorted by lowercase name.
