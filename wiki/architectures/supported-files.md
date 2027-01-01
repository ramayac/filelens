---
id: supported-files
title: Supported Files
type: concept
lifecycle: current
description: "Complete reference of text, code, archive, media, book, and binary formats supported by FileLens."
sources:
  - file: cmd/filelens/main.go
  - file: internal/lang/all/all.go
  - file: internal/meta/meta.go
  - file: internal/epub/epub.go
  - file: internal/pdf/pdf.go
tags:
  - reference
  - formats
  - languages
related:
  - modular-languages
  - inspectors-and-navigation
  - pager-and-buffer
---
# Supported Files

FileLens (`fl`) is strictly **read-only** and auto-detects formats by filename, extension, or magic bytes.

## Text, Code, and Markup

| Format | Extensions / Filenames | Interactive Features and Toggles | Link Navigation (`Tab` → `Enter`) | `-m` Metadata |
| :--- | :--- | :--- | :--- | :--- |
| **Go** | `.go`, `go.mod` | Multiline `/* */` and `` ` `` highlighting | Local `go.mod` and `$GOROOT` imports | Language, lines, LF/CRLF |
| **Shell** | `.sh`, `.bash`, `.zsh`, `.ksh`, `.fish`, `.bashrc`, `.zshrc`, `.profile`, `#!/bin/sh` | Shebangs, `#` comments, `$VAR`/`${VAR}`, keywords, strings | — | Language, lines, LF/CRLF |
| **YAML** | `.yml`, `.yaml` | Keys, `---`/`...` markers, `&`/`*` anchors, booleans, numbers, `#` comments | — | Language, lines, LF/CRLF |
| **Python** | `.py`, `.pyi`, `.pyw`, `#!/usr/bin/env python3` | Multiline `"""`/`'''` strings, `@decorator`, keywords, types, `#` comments | — | Language, lines, LF/CRLF |
| **TypeScript** | `.ts`, `.tsx`, `.mts`, `.cts`, `.spec.ts` | Multiline `/* */` and `` ` `` templates, `@decorator`, TS keywords and types | — | Language, lines, LF/CRLF |
| **JavaScript / Node / p5.js** | `.js`, `.jsx`, `.mjs`, `.cjs`, `.spec.js`, `#!/usr/bin/env node` | Multiline `/* */` and `` ` `` templates, JS/Node keywords, p5.js sketch builtins | — | Language, lines, LF/CRLF |
| **Java** | `.java` | Multiline `/* */` comments, `@Annotation`, Java keywords and standard types | — | Language, lines, LF/CRLF |
| **Processing** | `.pde` | Processing sketch builtins (`setup`, `draw`, `size`, `PVector`, `color`) | — | Language, lines, LF/CRLF |
| **CSS / SCSS / Less** | `.css`, `.scss`, `.less` | Multiline `/* */` comments, `@media`/`@import` directives, `#hex` colors, properties, `!important` | — | Language, lines, LF/CRLF |
| **Nix** | `.nix` | Multiline `''...''` strings, `#` and `/* */` comments, `${...}`, Nix keywords and builtins | — | Language, lines, LF/CRLF |
| **RPM Spec** | `.spec` | `%prep`/`%build`/`%files` directives, `%{macro}`, `Name:`/`Version:` headers, `#` comments | — | Language, lines, LF/CRLF |
| **JSON / JSONL** | `.json`, `.jsonl`, `.ndjson` | `p` pretty-print toggle | — | Language, lines, LF/CRLF |
| **Markdown** | `.md`, `.markdown`, `.mdx`, `.mmd`, `.mermaid` | `v` inline Unicode Mermaid diagrams (`flowchart`, `sequenceDiagram`) | Relative files, `#heading` anchors, inline image links | Language, lines, LF/CRLF |
| **HTML / XML** | `.html`, `.htm`, `.xml`, `.svg`, `.xhtml` | Tag/attribute/entity and multiline `<!-- -->` highlighting | Relative `href` and `src` | Language, lines, LF/CRLF |
| **CSV / TSV** | `.csv`, `.tsv` | Opens as an aligned Unicode box-drawing table (`--csv-table`, grapheme-safe widths); press `t` to toggle raw CSV | — | Language, lines, LF/CRLF |
| **Makefile** | `Makefile`, `GNUmakefile`, `*.mk` | Targets, `.PHONY`, `$(VAR)` expansions, recipes | — | Language, lines, LF/CRLF |
| **Docker** | `Dockerfile`, `Dockerfile.*`, `*.dockerfile`, `.dockerignore` | Instructions, `AS stage`, `--flags`, `$VAR`, `\` continuations | — | Language, lines, LF/CRLF |
| **Env / Properties** | `.env`, `.env.*`, `*.properties`, `*.ini`, `*.conf`, `*.cfg` | `S` / `--mask-secrets` value masking, `[sections]`, `${VAR}` | — | Language, lines, LF/CRLF |
| **M3U Playlists** | `.m3u`, `.m3u8`, `#EXTM3U` | `#EXTINF` duration/title and HLS directive highlighting | Local tracks (opens MP3/FLAC card directly) | Language, lines, LF/CRLF |
| **SRT Subtitles** | `.srt` | Cue numbers, `-->` timestamps, inline `<i>`/`<b>`/`<font>` tags | — | Language, lines, LF/CRLF |
| **NFO / DIZ** | `.nfo`, `.diz` | Release info keys, art borders, `c` CP437 → UTF-8 art decode | — | Language, lines, LF/CRLF |
| **LET / LRC** | `.let`, `.lrc` | `[timestamps]`/`[tags]`, `Key: Value` headers, comments | — | Language, lines, LF/CRLF |
| **Gzip Text** | `*.gz` (magic `1f 8b`) | Transparent decompression (capped at 64 MiB) | Inherits inner format | Size, lines |
| **Plain Text** | Any other UTF-8 file | Full pager, smartcase search, filter, word wrap (`w` / `[wrap]`), live reload | — | Lines, LF/CRLF |

## Books, Media, Archives, and Binary

| Format | Extensions / Magic | Interactive Features | `-m` / `--json` Metadata |
| :--- | :--- | :--- | :--- |
| **EPUB Books** | `.epub` (`PK\x03\x04` + `application/epub+zip`) | Pure-Go OPF and XHTML-to-Markdown reader with Table of Contents, word wrap on by default, and `v` cover art view | Chapters, cover art, Title, Author, Language, Publisher, Date |
| **PDF Documents** | `.pdf` (`%PDF-`) | Pure-Go per-page text extraction (`internal/pdf/gopdf`) + `pdfinfo`/`pdftotext` fallback; press `v` for visual pages via `pdftoppm`/`mutool` (`z` cycles `fit`/`wide`/`orig`, `b` toggles OCR bounding boxes), `o` / `--ocr` for scanned PDF OCR via `picgrep` | Pages, PDF version, Title, Author, Subject, Creator, Producer, plus `ocr_text`/`ocr_pages`/`ocr_regions` with `--ocr` on scanned PDFs |
| **ZIP Archives** | `.zip`, `.jar`, `.whl`, `.apk` (`PK\x03\x04`) | Read-only entry browser, `/` filter, `s` sort, `Enter` in-memory preview, `←`/`→` siblings and `Home`/`u` parent dir in Browse Mode (capped at 100k entries / 32 MiB preview) | Entry count, raw/packed size, ratio, comment |
| **ISO 9660 Images** | `.iso` (sector 16 `CD001`) | Read-only directory tree via `io.ReaderAt` (never loads full ISO into RAM), `Enter` in-memory preview | Volume ID, block size, entries, data size |
| **Images** | `.png`, `.jpg`/`.jpeg`, `.gif`, `.webp`, `.heic`/`.heif` | Kitty Graphics Protocol or 24-bit TrueColor half-blocks (`▀`), `z` scale modes (`fit`/`wide`/`orig`), `+`/`-` zoom, lazy `m` metadata overlay, `o` searchable `picgrep` OCR text, `b` OCR bounding boxes, `100` MP pixel-bomb guard; HEIC decodes pixels via `heif-convert`/`heif-dec`/`sips` with metadata fallback | Dimensions, bit depth, color type, DPI, JPEG/HEIC EXIF, HEIC brand/rotation, PNG chunks, plus `ocr_text`/`ocr_regions` with `--ocr` |
| **Audio (MP3 / FLAC)** | `.mp3` (`ID3` / MPEG sync), `.flac` (`fLaC`) | Tag and stream info card with embedded cover art (`APIC` / `PICTURE`); never decodes or plays audio | Format, duration, sample rate, bit depth, channels, bitrate, cover art, ID3/Vorbis tags |
| **BitTorrent** | `.torrent` (Bencode) | Formatted InfoHash, trackers, piece info, and full file tree (capped at 100k files) | SHA-1 InfoHash, total size, file count, piece length/count, announce, comment, creator |
| **Other Binary** | Any file with NUL bytes in first 8 KB | Canonical 16-byte hex and ASCII dump (capped at 1 MiB) | Format (`Binary`), file size, mtime |
| **Directories** | Any folder (`fl ./dir`, or `Home`/`u` in `-b` mode) | Read-only directory browser (`/` filter, `s` sort, `.` hidden files, cursor kept on last viewed file after `Home`) | Format (`Directory`), entry/dir/file/symlink counts, total size |
