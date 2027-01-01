---
id: inspectors-and-navigation
title: Inspectors, Metadata, and Navigation
type: concept
lifecycle: current
description: "Read-only archive, image, audio, torrent, and metadata inspectors plus link history and Browse Mode."
sources:
  - file: cmd/filelens/main.go
  - file: cmd/filelens/interactive.go
  - file: internal/plugin/host.go
  - file: internal/plugin/config.go
  - file: internal/plugin/drawer.go
  - file: internal/plugin/builtins/builtins.go
  - file: internal/plugin/builtins/ocr_plugin.go
  - file: internal/ocr/ocr.go
  - file: internal/archive/zip.go
  - file: internal/archive/iso.go
  - file: internal/epub/epub.go
  - file: internal/image/image.go
  - file: internal/lang/csv/csv.go
  - file: internal/audio/audio.go
  - file: internal/pdf/pdf.go
  - file: internal/torrent/torrent.go
  - file: internal/meta/meta.go
  - file: internal/nav/nav.go
  - file: internal/fsnav/fsnav.go
  - file: internal/fsnav/stress_test.go
tags:
  - architecture
  - navigation
  - media
related:
  - pager-and-buffer
  - security-and-self-upgrade
  - lessons-learned
---
# Inspectors, Metadata, and Navigation

## Flat Interactive Loop and `PluginHost`

`runInteractive` in `cmd/filelens/interactive.go` runs a single flat `for` loop with zero recursion. Format inspectors, buffer transforms, visual viewer shortcuts, and metadata enrichers register explicitly in `internal/plugin/builtins` on an in-process `plugin.Host` (`CGO_ENABLED=0`, zero dynamic `.so` loading):

- **`InspectorPlugin`**: Unifies disk interactive inspection, in-memory archive preview (`viewInMemory`), and non-interactive `--cat` / `--lines` output in deterministic priority order (`epub` registers before `archive`, so disabling `epub` inspects `.epub` files as raw `.zip` archives).
- **`CatOverridePlugin`**: Allows helper plugins (such as `ocr` when `--ocr` / `FILELENS_OCR` is active) to override `--cat` / `--lines` output on matching targets without coupling format inspectors directly to helper implementations.
- **`TransformPlugin`**: Attaches one or more key-toggled buffer transforms (`csv_table`, `json_pretty`, `secret_mask`, `mermaid`, `cp437`) to the pager.
- **`ViewerActionPlugin`**: Attaches secondary view shortcuts and typed `image.Image` overlays (`epub_cover` `v`, `pdf_visual` `v`, and `ocr` `o` / `b`) to `pager` or `imageview.RunViewer` only while enabled.
- **`MetaEnricherPlugin`**: Receives `meta.EnrichTarget` (separating regular disk files from in-memory/archive payloads) and contributes properties and tags during `meta.ExtractWithOptions` (`-m`, `--json`, directory `i` spot popup, and image `m` overlay).
- **`P` Plugins & Mods Drawer**: Pressing `P` (`Shift+P`) in any interactive view (including nested cover art and visual PDF pages, preserving the active page) opens the grouped drawer (`Format Inspectors`, `Transforms & Views`, `Media & External Tools`). `Space` toggles the selected plugin live with transactional rollback and saves `plugins.<id>.enabled` atomically (`0600`) to `~/.config/filelens/config.json` (`$XDG_CONFIG_HOME/filelens/config.json` or `$FILELENS_CONFIG`), preserving unknown JSON keys.

## Read-Only Inspectors

- **ZIP (`internal/archive/zip.go`)**: Reads the Central Directory in $O(1)$ without extracting to disk. Supports `/` filter, `s` sort, and `Enter` in-memory preview (capped at 100,000 entries and 32 MiB per entry).
- **ISO 9660 (`internal/archive/iso.go`)**: Reads sector 16 (`CD001`) and walks directory sectors through `io.ReaderAt`. It never loads multi-GB `.iso` files into RAM and guards against directory loops (max depth 32, visited LBA set).
- **Images (`internal/image/image.go`, `internal/ocr/ocr.go`)**: Decodes PNG, JPEG, GIF, and WebP. Uses Kitty Graphics Protocol (`q=2` quiet mode) on Kitty, Ghostty, and WezTerm, or 24-bit TrueColor half-blocks (`▀`) everywhere else. Emits `KittyClearSeq` (`\x1b_Ga=d,d=A,q=2\x1b\\`) on redraw and exit. Press `z` to cycle `fit` (exact aspect ratio via single-axis `r=` or `c=`), `wide` (`c=` only), and `orig` (1:1 native pixels). When the `ocr` plugin is enabled and `picgrep` is on `$PATH` (or `FILELENS_PICGREP`), press `o` to inspect reading-order OCR lines and `@region` spans in the searchable pager, or press `b` to toggle 2px emerald OCR bounding boxes in memory.
- **Audio (`internal/audio/audio.go`)**: Pure-Go MP3 (ID3v1/v2 + MPEG frame header) and FLAC (`STREAMINFO`, `VORBIS_COMMENT`, `PICTURE`) header parsers. Displays tags, stream properties, and embedded cover art without decoding or playing PCM audio.
- **EPUB (`internal/epub/epub.go`)**: Zero-dependency pure-Go EPUB reader (`archive/zip` + `encoding/xml`) that parses OPF metadata, spine chapters, and XHTML into Markdown with a Table of Contents, automatic word wrap, and `v` cover art preview.
- **PDF (`internal/pdf/pdf.go`, `internal/pdf/gopdf/`)**: Vendored pure-Go parser with panic recovery and infinite-loop guards extracts PDF version, Info dictionary tags, and per-page text (capped at 500 pages). When a PDF uses AES encryption or XRef streams, `EnrichFromPoppler` falls back to `pdfinfo` and `pdftotext` automatically (with 10-second subprocess timeouts). When `pdftoppm` or `mutool` is on `$PATH`, pressing `v` renders pages visually through `imageview.RunViewer` with `z` scale modes (`fit`, `wide`, `orig`). When `picgrep` is installed, pressing `o` extracts OCR text (and pressing `b` in visual mode toggles 2px emerald OCR bounding boxes on the active page), while `--ocr` enriches `--cat` and `-m` / `--json` on scanned PDFs (capped at 5 pages in batch modes).
- **CSV / TSV Tables (`internal/lang/csv/csv.go`)**: Opens `.csv` and `.tsv` files as aligned Unicode box-drawing tables (`┌─┬─┐`, `├─┼─┤`, `└─┴─┘`) by default (`--csv-table` / `FILELENS_CSV_TABLE`). Column widths use `rivo/uniseg` for accurate emoji and CJK alignment. Press `t` to toggle raw CSV with rainbow column colors.
- **BitTorrent (`internal/torrent/torrent.go`)**: Pure-Go Bencode parser (max nesting depth 64, max 100,000 files) that computes the SHA-1 InfoHash and lists trackers and files.
- **Unified Metadata Mode (`internal/meta/meta.go`)**: `-m` / `--meta` (and `--json`) extracts structured properties and tags across EPUB, PDF, audio, images (JPEG EXIF IFDs and PNG chunks), archives, torrents, directories, and text files, plus `MetaEnricherPlugin` hooks (such as `--ocr`).

## Link Navigation and Browse Mode

- **History Stack (`internal/nav/nav.go`)**: Stores `(Path, TopLine)` frames. `Tab` / `Shift-Tab` cycles visible links (`Esc` clears focus), `Enter` follows local links or copies external/non-Markdown links via OSC 52, `y` copies the focused link (or current file path), `Home` / `Ctrl-O` / `[` goes back, and `]` goes forward. From Markdown files, link opening is strictly limited to `.md`/`.markdown`/`.mdx` regular files, same-file `#heading` anchors, and directories containing `README.md`.
- **Browse Mode (`internal/fsnav/fsnav.go`, `internal/nav/nav.go`)**: Enabled by `-b` / `--browse`, `FILELENS_BROWSE=1`, or opening a directory (`fl .`). All viewers (image, audio, archive, PDF visual) return a unified `nav.BrowseAction`. `←` and `→` step through regular-file siblings (wrapping around and skipping unsafe nodes). `Home` or `u` returns to the read-only directory browser (`/` filter with match highlights, `s` sort, `.` hidden dotfiles, `i` quick metadata spot popup, `y` OSC 52 path copy, `?` help overlay, colorized permissions, and `~` shortened header path) with the cursor kept on the last viewed file.
- **Large-Directory Performance (`internal/fsnav/fsnav.go`)**: `Siblings()` uses `os.DirEntry.Type()` with zero `lstat` calls. `ListDir` skips eager per-entry `stat` when a directory has more than `1,000` entries and loads size, mode, and timestamp lazily for visible rows via `ensureStat()`. Bulk `stat` runs only when the user sorts by size or date. Each `Entry` caches `lowerName` for fast `/` filtering.
