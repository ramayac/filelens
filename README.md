# 🗃️🔍 FileLens (`fl`)

A read-only terminal file viewer and inspector written in Go, built for 64-bit Linux and macOS.

Open source code, logs, archives, images, audio tags, PDFs, EPUBs, or directories from a single static binary without modifying anything on disk.

## Features

- **Pager**: `mmap` for large files (sparse index above 64 MiB), streaming stdin (`cmd | fl`), `.gz` files, live `G` follow, `/` smartcase search, `f` line filter, `w` word wrap, and emoji/CJK-safe width handling.
- **Syntax highlighting**: See [Supported Files](wiki/architectures/supported-files.md) for the full list.
- **Directory & link navigation**: Browse directories (`fl .`), step through sibling files with `←`/`→` (`-b`), and follow links in Markdown, HTML, M3U, and Go imports (`Tab`/`Enter`, `Home`/`Ctrl-O` back). Supports optional Nerd Font or Unicode icons via `--icons`.


- **File inspectors**:
  - **Archives**: `.zip` and `.iso` (ISO 9660) browsing with in-memory file preview (`Enter`).
  - **Images**: PNG, JPEG, GIF, WebP, and HEIC/HEIF via Kitty Graphics Protocol or 24-bit TrueColor half-blocks (`▀`), lazy EXIF/PNG metadata (`m`), optional `heif-convert`/`heif-dec`/`sips` HEIC preview (metadata fallback otherwise), and optional `picgrep` OCR (`o` searchable text, `b` bounding boxes, `--ocr`).
  - **Audio**: MP3 (ID3v1/v2) and FLAC tags, stream properties, and embedded cover art (metadata only, no playback).
  - **EPUB**: Built-in reader with Table of Contents, word wrap, and cover art (`v`).
  - **PDF**: Built-in text and metadata extraction, optional visual page rendering with `pdftoppm` or `mutool` (`v`, `z` to cycle `fit`/`wide`/`orig`), and scanned PDF OCR (`o` searchable text, `b` bounding boxes in visual view, `--ocr`).
  - **BitTorrent & binary**: `.torrent` InfoHash, trackers, and file list; automatic hex + ASCII dump for binary files.
- **Metadata (`-m` / `--json`) & Folder Graph (`--graph`)**: Quick metadata summary for any file type, or one-shot read-only directory graph JSON (`--graph`, `--depth`, `--peek`, `-m`, `-a`) for scripting and AI agents.
- **Self-upgrade (`--upgrade`)**: Downloads the latest release, verifies SHA-256 `checksums.txt`, prevents downgrades, and replaces the binary atomically.

## Install

### Go Install

```bash
go install github.com/ramayac/filelens/cmd/filelens@latest
# Optional: create the short 'fl' alias next to filelens
ln -sf "$(go env GOPATH)/bin/filelens" "$(go env GOPATH)/bin/fl"
```

### Release Archive

Download the `.tar.gz` archive for 64-bit Linux (`linux/amd64`) from [Releases](https://github.com/ramayac/filelens/releases).

### Optional: Visual PDF Page Rendering

PDF text and metadata extraction work out of the box with no external tools. To render PDF pages visually with `v` (Kitty Graphics Protocol or TrueColor half-blocks), install `poppler` (`pdftoppm`) or `mupdf` (`mutool`):

```bash
# macOS (Homebrew)
brew install poppler
# or: brew install mupdf-tools

# Debian / Ubuntu
sudo apt-get install -y --no-install-recommends poppler-utils
# or: sudo apt-get install -y --no-install-recommends mupdf-tools
```

### Optional: Local Image & Scanned PDF OCR (`picgrep`)

When [`picgrep`](https://github.com/sunmodza/picgrep) is on `$PATH` (or set via `FILELENS_PICGREP`), the built-in `ocr` plugin unlocks `o` (searchable OCR text + `@region` span table), `b` (2px emerald bounding-box overlay on images and visual PDF pages), `fl --ocr --cat` (plain OCR text on images and scanned PDFs), and `fl -m --ocr --json` (OCR metadata properties on images and scanned PDFs).

### Copying Text

Mouse capture is off by default, so you can select text normally and press `Cmd+C` (macOS) or `Ctrl+Shift+C` (Linux). Press `l` to hide line numbers before selecting multiple lines. When `--mouse` is active, hold `Shift` while dragging to select text.

## Usage

```bash
fl                          # Open read-only directory browser in current folder
fl main.go                  # Interactive pager with syntax highlighting
fl -b photo1.jpg            # Browse mode: ←/→ step sibling files, Home/u opens parent dir
fl ./internal               # Read-only directory browser
fl archive.zip              # Read-only zip / .iso inspector (Enter previews in-memory)
fl book.epub                # EPUB reader with TOC, word wrap, and 'v' cover art
fl song.flac                # Audio tags, stream info & embedded cover art
fl -m photo.jpg             # Metadata-only summary (EXIF, dimensions, size)
fl -m --json *.flac         # Machine-readable JSON metadata
fl --graph --depth 3 --peek 10 ./src  # Read-only directory graph JSON for AI agents
fl --lines 10-30 main.go    # Pane mode (1-based inclusive line range)
fl --cat data.json          # Print highlighted output and exit
cat app.log | fl            # Stream stdin into interactive pager
fl --upgrade                # Self-upgrade to the latest verified release
```

## Keybindings

Press `?` inside FileLens for the built-in help overlay, or see [Keybindings](wiki/operations/keybindings.md) for the full list.

## Configuration

Press `P` (`Shift+P`) in any interactive view to open the **Plugins & Mods** drawer (`Space` toggles plugins live and saves `0600` state to `~/.config/filelens/config.json`, or `$XDG_CONFIG_HOME/filelens/config.json`). Run `fl --list-plugins` (or `fl --list-plugins --json`) to inspect plugin states from the CLI, and `--plugins epub,-csv_table` to override them per run.

Precedence order is `defaults < ~/.config/filelens/config.json < environment variables < CLI flags`:

`NO_COLOR`, `FILELENS_THEME` (`dark`|`light`), `FILELENS_ICONS` (`auto`|`nerd`|`unicode`|`none`), `FILELENS_TABSIZE` (`1-16`), `FILELENS_MOUSE`, `FILELENS_LINE_NUMBERS`, `FILELENS_WRAP`, `FILELENS_BROWSE`, `FILELENS_CSV_TABLE`, `FILELENS_MASK_SECRETS`, `FILELENS_RAW_ANSI`, `FILELENS_OCR`, `FILELENS_PICGREP`, `FILELENS_PLUGINS`, `FILELENS_GRAPH`, `FILELENS_GRAPH_DEPTH`, `FILELENS_GRAPH_PEEK`, `FILELENS_GRAPH_PEEK_BYTES`, `FILELENS_GRAPH_MAX_NODES`, `FILELENS_GRAPH_MAX_BYTES`, `FILELENS_CONFIG` (`none` disables disk config), `FILELENS_MEM_LIMIT` (MiB, default `512`).

See the [Project Wiki](wiki/index.md) for architecture, runbooks, and [Supported Files](wiki/architectures/supported-files.md).

## Development

```bash
make help        # List all targets
make test        # Run unit, snapshot, and PTY E2E tests
make lint        # Run go vet, gofmt, and wiki-engine lint check
make vuln        # Run govulncheck
make fuzz        # Run CLI and parser fuzz targets
```

## License

[MIT](LICENSE)
