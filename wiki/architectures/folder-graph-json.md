---
id: folder-graph-json
title: Folder Graph JSON Output (Draft Plan)
type: concept
lifecycle: planned
status: draft
created: "2026-12-07"
updated: "2026-12-07"
description: "Draft plan for one-shot directory graph JSON output with files, subfolders, metadata, and bounded peeks for AI agents."
sources:
  - file: internal/meta/meta.go
  - file: internal/fsnav/fsnav.go
  - file: internal/guard/guard.go
  - file: internal/config/config.go
tags:
  - plans
  - draft
  - json
  - agent
  - navigation
related:
  - inspectors-and-navigation
  - plans-and-safeguards
  - security-and-self-upgrade
---
# Folder Graph JSON Output (Draft Plan)

> Status: **Draft** (`lifecycle: planned`). Ready for review before implementation.

## Goal

Give AI agents and scripts a single non-interactive command that returns a complete graph of a directory as JSON. One call returns subfolders, files, symlinks, file metadata, and optional bounded content peeks without opening a TUI or running multiple shell commands.

## Proposed CLI Interface

All flags follow 12-factor conventions (CLI flag + `FILELENS_*` environment variable):

| Flag | Env Var | Default | Purpose |
| --- | --- | --- | --- |
| `--graph` | `FILELENS_GRAPH` | `false` | Emit directory graph as JSON to `stdout` and exit. |
| `--depth N` | `FILELENS_GRAPH_DEPTH` | `4` | Maximum directory depth (`0` = unlimited up to node cap). |
| `--peek N` | `FILELENS_GRAPH_PEEK` | `0` | Include up to `N` leading lines of UTF-8 text per text file. |
| `--peek-bytes N` | `FILELENS_GRAPH_PEEK_BYTES` | `2048` | Hard byte limit per file peek. |
| `-m` / `--meta` | — | `false` | Enrich file nodes with `internal/meta.Extract` (`format`, `properties`, `tags`). |
| `-a` / `--all` | — | `false` | Include hidden dotfiles and dot-directories. |
| `--max-nodes N` | `FILELENS_GRAPH_MAX_NODES` | `10000` | Stop walking after `N` nodes and set `truncated: true`. |
| `--max-bytes N` | `FILELENS_GRAPH_MAX_BYTES` | `16777216` | Hard cap on total embedded peek bytes (`16 MiB`). |

Example invocations:

```bash
fl --graph ./src
fl --graph --depth 3 --peek 15 ./docs
fl --graph -m --depth 2 ./assets
```

## Proposed JSON Schema

The output is a single JSON object with a recursive root `node` and an optional `edges` array for symlinks (and future cross-file links):

```json
{
  "schema_version": 1,
  "root": "/abs/path/to/dir",
  "generated_at": "2026-12-07T19:35:00Z",
  "truncated": false,
  "stats": {
    "dirs": 12,
    "files": 84,
    "symlinks": 2,
    "skipped": 0,
    "total_bytes": 412890
  },
  "node": {
    "id": ".",
    "name": "dir",
    "kind": "dir",
    "mode": "drwxr-xr-x",
    "mod_time": "2026-12-07T19:00:00Z",
    "children": [
      {
        "id": "README.md",
        "name": "README.md",
        "kind": "file",
        "size": 1420,
        "mode": "-rw-r--r--",
        "mod_time": "2026-12-07T18:45:00Z",
        "format": "Markdown",
        "meta": {
          "properties": { "lines": "42" }
        },
        "peek": "# Project\n...",
        "peek_truncated": true
      },
      {
        "id": "latest",
        "name": "latest",
        "kind": "symlink",
        "target": "releases/v0.5.1",
        "broken": false
      }
    ]
  },
  "edges": [
    { "from": "latest", "to": "releases/v0.5.1", "kind": "symlink" }
  ]
}
```

### Node Fields

- `id`: Slash-normalized path relative to `root` (`"."` for the root node).
- `name`: Base file or folder name.
- `kind`: `"dir"`, `"file"`, `"symlink"`, or `"other"`.
- `size`, `mode`, `mod_time`: Standard POSIX metadata from `os.DirEntry.Info()`.
- `format`: Fast extension/name match from `internal/lang` (always cheap, no file read required).
- `meta`: Present only when `-m` / `--meta` is set; reuses `internal/meta.Extract`.
- `peek` & `peek_truncated`: Present only when `--peek > 0` on valid UTF-8 text files; binary files are skipped automatically.
- `children` & `children_truncated`: Present on `"dir"` nodes; `children_truncated: true` marks directories stopped by `--depth` or `--max-nodes`.

## Safety and Performance Guarantees

1. **Strictly read-only**: Never modifies files or follows directory symlinks during traversal.
2. **Loop protection**: Records symlinks as `"symlink"` nodes and edges without descending into them. Also tracks visited `(dev, ino)` pairs on Unix.
3. **Unsafe node guard**: Skips FIFOs, sockets, and device files via `buffer.ValidatePathMode` and increments `stats.skipped`.
4. **Fast default scan**: Without `-m` or `--peek`, walking reads only directory entries and metadata (zero file content reads).
5. **Bounded memory and output**: Respects `FILELENS_MEM_LIMIT` (`internal/guard`), `--max-nodes`, `--peek-bytes`, and `--max-bytes`.
6. **Deterministic ordering**: Directories first, then files, sorted by lowercase name.

## Proposed Implementation Steps

1. Create `internal/graph/graph.go` with `Options`, `Graph`, `Node`, `Edge`, `Stats`, and `Build(root string, opts Options, reg *lang.Registry) (*Graph, error)`.
2. Add pure-Go bounded UTF-8 peek reader (checks null bytes / UTF-8 validity in the first `512` bytes before copying up to `N` lines or `PeekBytes`).
3. Add CLI flags and env vars in `internal/config/config.go` and dispatch non-interactive `--graph` execution in `cmd/filelens/main.go`.
4. Add unit tests in `internal/graph/graph_test.go`:
   - Nested directory tree and deterministic sorting.
   - Symlink loop safety and broken symlink detection.
   - Depth cap, node cap, and peek byte cap (`truncated: true`).
   - Binary file skip during `--peek` and `-m` metadata enrichment.
   - Stress test on a large directory tree (`10,000` files).
5. Update `docs/filelens.1`, `README.md`, and promote this wiki page from `lifecycle: planned` (`status: draft`) to `lifecycle: current`.

## Open Questions for Review

1. **Shape**: Do you prefer a nested `node.children` tree plus top-level `edges` (as above), or a flat `nodes[]` + `edges[]` adjacency list?
2. **Metadata default**: Should `--graph` skip `meta.Extract` unless `-m` is passed (fast `~20 ms` scan on 10k files), or extract rich metadata by default?
3. **Ignore rules**: Should `--graph` skip `.git` and `node_modules` by default, or follow `.gitignore` when an optional `--gitignore` flag is set?
4. **Cross-file edges**: In a later phase, should `--graph` also extract Markdown/code relative links into `edges[]`?
