# 🗃️🔍 FileLens (`fl`)

A fast, tiny, strictly read-only terminal file viewer and inspector written in Go, designed for 64-bit Linux and macOS.

## Features

- **Fast Pager**: Read-only `mmap` for large files (≥ 4 MiB), streaming stdin (`cmd | fl`), transparent `.gz`, non-blocking `G` live reload (`tail -f` with live keyboard), smartcase `/` search, `f` line filtering, word-boundary wrap (`w` / `[wrap]`), and grapheme-safe emoji/CJK rendering.
- **Modular Syntax Highlighting**: `.go`, `.sh`/`.bash`/`.zsh`, `.yml`/`.yaml`, `.py`, `.ts`/`.tsx`/`.js`/`.jsx` (Node.js & p5.js), `.java`, `.pde` (Processing), `.css`/`.scss`/`.less`, `.nix`, `.spec`, `.json`/`.jsonl` (`p` pretty-print), `.md` (`v` Unicode Mermaid diagrams), `.html`/`.xml`, `.csv`/`.tsv` (`t` table align), `Makefile`, `Dockerfile`, `.env` (`S` mask secrets), `.m3u`, `.srt`, `.nfo` (`c` CP437), and `.let`/`.lrc` — see [Supported Files](wiki/architectures/supported-files.md) for the full table.
- **Link & Browse Navigation**: Follow Markdown, HTML, M3U, and Go import links (`Tab` → `Enter`, `Home`/`Ctrl-O` back, `]` forward), or open Browse Mode (`-b` / `fl <dir>`) to step through sibling files with `←`/`→` and return to the parent directory with `Home` or `u`.
- **Inspectors (Strictly Read-Only)**:
  - **Archives**: `.zip` and ISO 9660 (`.iso`) browsers with in-memory `Enter` drill-down.
  - **Images**: PNG, JPEG, GIF, WebP via Kitty Graphics Protocol or 24-bit TrueColor half-blocks (`▀`), plus EXIF/PNG metadata toggle (`m`).
  - **Audio**: MP3 (ID3v1/v2 + MPEG) and FLAC (`STREAMINFO`/`VORBIS_COMMENT`/`PICTURE`) tags with embedded cover art (never decodes or plays audio).
  - **EPUB Books**: Pure-Go OPF and XHTML-to-Markdown book reader with Table of Contents, automatic word wrap, and `v` cover art preview.
  - **PDF**: Pure-Go page text and metadata extractor (`-m` / `--json`), plus optional `v` visual page rendering via `pdftoppm` or `mutool` through Kitty / TrueColor (`z` cycles `fit`/`wide`/`orig`).
  - **BitTorrent**: `.torrent` Bencode inspector with SHA-1 InfoHash, trackers, and file list.
  - **Binary**: Automatic canonical hex + ASCII dump fallback.
- **Unified Metadata Mode (`-m` / `--json`)**: Instant `exiftool`/`mediainfo`-style summary for any file type, with JSON output for `jq`.
- **Fail-Closed Self-Upgrade (`--upgrade`)**: Verifies SHA-256 `checksums.txt`, enforces semver downgrade protection, and atomically replaces the binary.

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

FileLens extracts PDF text and metadata in pure Go with no extra tools. To render PDF pages visually with the `v` key (Kitty Graphics Protocol or TrueColor half-blocks), install `poppler` (`pdftoppm`) or `mupdf` (`mutool`):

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
fl book.epub                # Pure-Go EPUB reader with TOC, word wrap & 'v' cover art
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

## Configuration (12-Factor)

All settings are controlled via environment variables and CLI flags (flags take precedence):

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
