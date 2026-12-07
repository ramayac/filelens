# 🗃️🔍 FileLens (`fl`)

A read-only terminal file viewer and inspector written in Go, built for 64-bit Linux and macOS.

Open source code, logs, archives, images, audio tags, PDFs, EPUBs, or directories from a single static binary without modifying anything on disk.

## Features

- **Pager**: `mmap` for large files (sparse index above 64 MiB), streaming stdin (`cmd | fl`), `.gz` files, live `G` follow, `/` smartcase search, `f` line filter, `w` word wrap, and emoji/CJK-safe width handling.
- **Syntax highlighting**: Go, Shell, YAML, Python, TypeScript/JavaScript, Java, Processing, CSS/SCSS/Less, Nix, RPM `.spec`, JSON (`p` pretty-print), Markdown (`v` Mermaid diagrams), HTML/XML, CSV/TSV (`t` table view), Makefile, Dockerfile, `.env` (`S` secret masking), M3U, SRT, NFO (`c` CP437), and `.let`/`.lrc`. See [Supported Files](wiki/architectures/supported-files.md) for the full list.
- **Directory & link navigation**: Browse directories (`fl .`), step through sibling files with `←`/`→` (`-b`), and follow links in Markdown, HTML, M3U, and Go imports (`Tab`/`Enter`, `Home`/`Ctrl-O` back). Supports optional Nerd Font or Unicode icons via `--icons`.
- **File inspectors**:
  - **Archives**: `.zip` and `.iso` (ISO 9660) browsing with in-memory file preview (`Enter`).
  - **Images**: PNG, JPEG, GIF, and WebP via Kitty Graphics Protocol or 24-bit TrueColor half-blocks (`▀`), plus EXIF/PNG metadata (`m`).
  - **Audio**: MP3 (ID3v1/v2) and FLAC tags, stream properties, and embedded cover art (metadata only, no playback).
  - **EPUB**: Built-in reader with Table of Contents, word wrap, and cover art (`v`).
  - **PDF**: Built-in text and metadata extraction, plus optional visual page rendering with `pdftoppm` or `mutool` (`v`, `z` to cycle `fit`/`wide`/`orig`).
  - **BitTorrent & binary**: `.torrent` InfoHash, trackers, and file list; automatic hex + ASCII dump for binary files.
- **Metadata output (`-m` / `--json`)**: Quick summary for any file type, with JSON output for scripting or `jq`.
- **Self-upgrade (`--upgrade`)**: Downloads the latest release, verifies SHA-256 `checksums.txt`, prevents downgrades, and replaces the binary atomically.

## Install

### Go Install

```bash
go install github.com/ramayac/filelens/cmd/filelens@latest
# Optional: create the short 'fl' alias next to filelens
ln -sf "$(go env GOPATH)/bin/filelens" "$(go env GOPATH)/bin/fl"
```

### Release Archive

Download the `.tar.gz` archive for 64-bit Linux or macOS from [Releases](https://github.com/ramayac/filelens/releases):

```bash
# Example (Linux amd64)
tar -xzf filelens_<version>_linux_amd64.tar.gz
sudo install -m755 filelens /usr/local/bin/filelens
sudo ln -sf /usr/local/bin/filelens /usr/local/bin/fl

# Or build from source
make build
sudo make install
```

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

### Copying Text

Mouse capture is off by default, so you can select text normally and press `Cmd+C` (macOS) or `Ctrl+Shift+C` (Linux). Press `l` to hide line numbers before selecting multiple lines. When `--mouse` is active, hold `Shift` while dragging to select text.

## Usage

```bash
fl main.go                  # Interactive pager with syntax highlighting
fl -b photo1.jpg            # Browse mode: ←/→ step sibling files, Home/u opens parent dir
fl ./internal               # Read-only directory browser
fl archive.zip              # Read-only zip / .iso inspector (Enter previews in-memory)
fl book.epub                # EPUB reader with TOC, word wrap, and 'v' cover art
fl song.flac                # Audio tags, stream info & embedded cover art
fl -m photo.jpg             # Metadata-only summary (EXIF, dimensions, size)
fl -m --json *.flac         # Machine-readable JSON metadata
fl --lines 10-30 main.go    # Pane mode (1-based inclusive line range)
fl --cat data.json          # Print highlighted output and exit
cat app.log | fl            # Stream stdin into interactive pager
fl --upgrade                # Self-upgrade to the latest verified release
```

## Keybindings

| Key | Action |
| :--- | :--- |
| `j` / `k`, `↑` / `↓` | Scroll line down / up |
| `Space` / `b`, `PgDn` / `PgUp` | Page down / up |
| `g` / `G` | Top / bottom (`G` enables live follow mode) |
| `/` / `n` / `N` | Smartcase search (`[i/N]` match counter) / next / previous match |
| `f` | Filter visible lines by pattern |
| `?` | Open in-app keybinding help overlay |
| `y` | Copy current or selected file path to clipboard (OSC 52) |
| `i` | In directory browser: quick metadata popup (`spot`) |
| `Tab` / `Enter` | Cycle and follow links (Markdown, HTML, Go imports, M3U) |
| `Home` / `Ctrl-O` / `[` / `]` | Back to previous page or directory view / history forward |
| `←` / `→`, `Home` / `u` | In `-b` browse mode: prev/next sibling file, return to parent dir |
| `l` / `w` | Toggle line numbers / word wrap (`[wrap]`) |
| `p` / `t` / `S` / `v` / `c` | Format toggles (JSON pretty, CSV table, `.env` mask, Mermaid/PDF/EPUB visual, NFO CP437) |
| `z` | Cycle image and visual PDF scale mode (`fit`, `wide`, `orig`) |
| `q` | Quit |

## Configuration

Settings can be set via environment variables or CLI flags (flags take precedence):

`NO_COLOR`, `FILELENS_THEME` (`dark`|`light`), `FILELENS_ICONS` (`auto`|`nerd`|`unicode`|`none`), `FILELENS_TABSIZE` (`1-16`), `FILELENS_MOUSE`, `FILELENS_LINE_NUMBERS`, `FILELENS_WRAP`, `FILELENS_BROWSE`, `FILELENS_CSV_TABLE`, `FILELENS_MEM_LIMIT` (MiB, default `512`).

See the [Project Wiki](wiki/index.md) for architecture, runbooks, and [Supported Files](wiki/architectures/supported-files.md).

## Development

```bash
make help        # List all targets
make test        # Run unit, snapshot, and PTY E2E tests
make lint        # Run go vet, gofmt, and wiki-engine lint check
make vuln        # Run govulncheck
make fuzz        # Run FuzzParseArgs
```

## License

[MIT](LICENSE)
