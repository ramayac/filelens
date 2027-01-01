---
id: keybindings
title: Keybindings Reference
type: concept
lifecycle: current
description: "Interactive keybindings for the pager, search, directory browser, browse mode, and format toggles."
sources:
  - file: internal/pager/pager.go
  - file: internal/fsnav/fsnav.go
  - file: internal/image/image.go
  - file: internal/term/overlay.go
  - file: internal/plugin/drawer.go
  - file: internal/plugin/builtins/ocr_plugin.go
tags:
  - navigation
  - ui
  - reference
related:
  - pager-and-buffer
  - inspectors-and-navigation
---
# FileLens Keybindings

Press `?` inside FileLens at any time to open the built-in keybinding overlay.

## Pager & Scrolling

| Key | Action |
| :--- | :--- |
| `j` / `k`, `↑` / `↓` | Scroll line down / up |
| `Space` / `b`, `PgDn` / `PgUp` | Page down / up |
| `H` / `L` | Scroll horizontally left / right (works even in `-b` browse mode) |
| `g` / `G` | Jump to top / bottom (`G` enables live follow mode) |
| `l` | Toggle line numbers |
| `w` | Toggle word wrap (`[wrap]`) |
| `r` | Reload file from disk (keeps cached copy if deleted) |
| `y` | Copy focused link or current file path to clipboard (OSC 52) |
| `?` | Open in-app keybinding help overlay |
| `q` | Step back one level when opened from a folder/link; quit at top level (`Ctrl-C` always quits) |

## Search & Filter

| Key | Action |
| :--- | :--- |
| `/` | Smartcase search (`[i/N]` match counter) |
| `n` / `N` | Next / previous search match |
| `f` | Filter visible lines by pattern |
| `Esc` | Dismiss link focus, active line filter, or search highlight |

## Navigation & Browse Mode

| Key | Action |
| :--- | :--- |
| `Tab` / `Shift-Tab` | Cycle visible links (`Esc` clears focus) |
| `Enter` | Open focused local link (strictly `.md`/`.markdown`/`.mdx`, `#heading`, or `README.md` dir from Markdown) or copy external/non-md link via OSC 52 |
| `Home` / `Ctrl-O` / `[` | Go back to previous page or directory view |
| `]` | Go forward in history |
| `{` / `}` | Step to previous / next CLI file argument across all viewers |
| `←` / `→` | Step to previous / next sibling file (in `-b` browse mode at column 0) |
| `Home` / `u` | Return to parent directory browser (in `-b` browse mode) |

## Directory Browser (`fl <dir>`)

| Key | Action |
| :--- | :--- |
| `j` / `k`, `↑` / `↓` | Move selection down / up |
| `Enter` | Open selected file or enter directory |
| `/` | Filter entries by name |
| `s` | Cycle sort order (name, size, modified time) |
| `.` | Toggle hidden dotfiles |
| `r` | Refresh directory (walks up to nearest existing ancestor if deleted) |
| `i` | Open quick metadata popup (`spot`) |
| `y` | Copy selected path to clipboard (OSC 52) |
| `q` / `Esc` | Step up to parent folder when deeper than launch directory; quit at launch directory (`Ctrl-C` always quits) |

## Format & Media Toggles

| Key | Action |
| :--- | :--- |
| `p` | Toggle JSON pretty-print |
| `t` | Toggle CSV/TSV Unicode table view |
| `S` | Toggle `.env` secret masking |
| `v` | Toggle visual view (Mermaid diagrams, PDF pages, EPUB cover art) |
| `c` | Toggle CP437 decoding for `.nfo` files |
| `m` | Toggle EXIF/PNG metadata in image viewer |
| `o` | Extract & search `picgrep` OCR text on images, scanned PDFs, and visual PDF pages |
| `b` | Toggle 2px emerald `picgrep` OCR bounding boxes in image and visual PDF viewers |
| `z` | Cycle image and visual PDF scale mode (`fit`, `wide`, `orig`) |
| `P` | Open Plugins & Mods drawer (`Space` toggles & saves `config.json`, `y` copies `FILELENS_PLUGINS`) |
