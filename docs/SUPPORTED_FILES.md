# Supported Files

FileLens (`fl`) is strictly **read-only** and auto-detects formats by filename, extension, or magic bytes.

## Text, Code & Markup

| Format | Extensions / Filenames | Interactive Features & Toggles | Link Navigation (`Tab` → `Enter`) | `-m` Metadata |
| :--- | :--- | :--- | :--- | :--- |
| **Go** | `.go`, `go.mod` | Multiline `/* */` & `` ` `` highlighting | Local `go.mod` & `$GOROOT` imports | Language, lines, LF/CRLF |
| **JSON / JSONL** | `.json`, `.jsonl`, `.ndjson` | `p` pretty-print toggle | — | Language, lines, LF/CRLF |
| **Markdown** | `.md`, `.markdown`, `.mdx`, `.mmd`, `.mermaid` | `v` inline Unicode Mermaid diagrams (`flowchart`, `sequenceDiagram`) | Relative files, `#heading` anchors, `![alt](img)` | Language, lines, LF/CRLF |
| **HTML / XML** | `.html`, `.htm`, `.xml`, `.svg`, `.xhtml` | Tag/attribute/entity & multiline `<!-- -->` highlighting | Relative `href` & `src` | Language, lines, LF/CRLF |
| **CSV / TSV** | `.csv`, `.tsv` | Opens as an aligned Unicode box-drawing table (`--csv-table`, grapheme-safe widths); press `t` to toggle raw CSV with rainbow columns | — | Language, lines, LF/CRLF |
| **Makefile** | `Makefile`, `GNUmakefile`, `*.mk` | Targets, `.PHONY`, `$(VAR)` expansions, recipes | — | Language, lines, LF/CRLF |
| **Docker** | `Dockerfile`, `Dockerfile.*`, `*.dockerfile`, `.dockerignore` | Instructions, `AS stage`, `--flags`, `$VAR`, `\` continuations | — | Language, lines, LF/CRLF |
| **Env / Properties** | `.env`, `.env.*`, `*.properties`, `*.ini`, `*.conf`, `*.cfg` | `S` / `--mask-secrets` value masking, `[sections]`, `${VAR}` | — | Language, lines, LF/CRLF |
| **M3U Playlists** | `.m3u`, `.m3u8`, `#EXTM3U` | `#EXTINF` duration/title & HLS directive highlighting | Local tracks (opens MP3/FLAC card directly) | Language, lines, LF/CRLF |
| **SRT Subtitles** | `.srt` | Cue numbers, `-->` timestamps, inline `<i>`/`<b>`/`<font>` tags | — | Language, lines, LF/CRLF |
| **NFO / DIZ** | `.nfo`, `.diz` | Release info keys, art borders, `c` CP437 → UTF-8 art decode | — | Language, lines, LF/CRLF |
| **LET / LRC** | `.let`, `.lrc` | `[timestamps]`/`[tags]`, `Key: Value` headers, comments | — | Language, lines, LF/CRLF |
| **Gzip Text** | `*.gz` (magic `1f 8b`) | Transparent decompression (capped at 64 MiB) | Inherits inner format | Size, lines |
| **Plain Text** | Any other UTF-8 file | Full pager, search, filter, wrap, live reload | — | Lines, LF/CRLF |

## Media, Archives & Binary

| Format | Extensions / Magic | Interactive Features | `-m` / `--json` Metadata |
| :--- | :--- | :--- | :--- |
| **ZIP Archives** | `.zip`, `.jar`, `.whl`, `.apk`, `.epub` (`PK\x03\x04`) | Read-only entry browser, `/` filter, `s` sort, `Enter` in-memory preview (capped at 100k entries / 32 MiB preview) | Entry count, raw/packed size, ratio, comment |
| **ISO 9660 Images** | `.iso` (sector 16 `CD001`) | Read-only directory tree via `io.ReaderAt` (never loads full ISO into RAM), `Enter` in-memory preview | Volume ID, block size, entries, data size |
| **Images** | `.png`, `.jpg`/`.jpeg`, `.gif`, `.webp` | Kitty Graphics Protocol or 24-bit TrueColor half-blocks (`▀`), `+`/`-` zoom, `m` metadata overlay, `←`/`→` browse | Dimensions, bit depth, color type, DPI, JPEG EXIF, PNG `tEXt`/`zTXt`/`iTXt`/`eXIf` |
| **Audio (MP3 / FLAC)** | `.mp3` (`ID3` / MPEG sync), `.flac` (`fLaC`) | Tag & stream info card with embedded cover art (`APIC` / `PICTURE`); never decodes or plays audio | Format, duration, sample rate, bit depth, channels, bitrate, cover art, ID3/Vorbis tags |
| **PDF Documents** | `.pdf` (`%PDF-`) | Pure-Go per-page text extraction in the pager; press `v` to render pages visually with `pdftoppm` or `mutool` (Kitty / TrueColor) | Pages, PDF version, Title, Author, Subject, Creator, Producer |
| **BitTorrent** | `.torrent` (Bencode) | Formatted InfoHash, trackers, piece info, and full file tree (capped at 100k files) | SHA-1 InfoHash, total size, file count, piece length/count, announce, comment, creator |
| **Other Binary** | Any file with NUL bytes in first 8 KB | Canonical 16-byte hex + ASCII dump (capped at 1 MiB) | Format (`Binary`), file size, mtime |
| **Directories** | Any folder (`fl ./dir`, or `Home`/`u` in `-b` mode) | Read-only directory browser (`/` filter, `s` sort, `.` hidden files, `Enter`/`→` open, `Home`/`u`/`←` parent) | Rejected safely by `ValidatePathMode` in `-m` |
