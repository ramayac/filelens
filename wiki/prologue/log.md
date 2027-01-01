---
id: log
title: Wiki Log
lifecycle: current
description: "Append-only timeline of wiki maintenance activity."
---
# Wiki Log

Append-only timeline of wiki maintenance activity.

## [2027-01-01] ingest | Document v0.9.1 gosec G115 fix and PR #15 / v0.9.2 insights

- Added Lesson 12 (`gosec` `G115` integer overflow guards in `internal/heic/heic.go` commit `39f5848` and `CI` vs. `Release` divergence after `v0.9.1`) and Lesson 13 (PR `#15` `feat/ocr-plugin` insights: `CatOverridePlugin` decoupling, concurrent subprocess pipe draining, poppler-free CI runner behavior, and `linux/amd64`-only releases) to `wiki/incidents/lessons-learned.md`.
- Updated `wiki/operations/release-and-testing.md` to match `.goreleaser.yaml` (`linux/amd64` only after PR `#15`).

## [2027-01-01] ingest | v0.9.1 polish: HEIC metadata/preview, --graph JSON, nested q back, parser fuzzing, and UX cleanup

- Trimmed dead exports (`plugin.GroupMetadata`, `RunDrawer` `changed bool`, `pdfview.RenderText`, unexported `builtins.buildViewerExtraKeys`) and reused `RunPager`'s resolved `ActionSpecs` in `cmd/filelens/interactive.go`.
- Added transient `Running OCR…` / `Running PDF OCR…` status bar feedback, lazy image metadata loading (`m`/`i`), `config.json` option hints in the `P` drawer, and nested `q` back-navigation across files and subfolders (`Ctrl+C` always quits).
- Added parser fuzz targets (`pdf.Parse`, `epub.Parse`, `archive.FromBytes`, `torrent.Parse`, `ocr` JSON, `heic.Parse`), enabled `fuzz-gate` in `release.yml` + monthly schedule in `fuzz.yml`, and lifted coverage on `internal/meta`, `internal/image`, and `internal/pdf` to ~80%.
- Added pure-Go ISOBMFF HEIC metadata + optional visual preview (`internal/heic`) and read-only `--graph` directory JSON output (`internal/graph`), promoting `wiki/architectures/folder-graph-json.md` to `lifecycle: current`.

## [2027-01-01] ingest | Harden OCR plugin boundaries, viewer overlays, and metadata contract

- Added `CatOverridePlugin`, `meta.EnrichTarget`, and `sync.RWMutex` state guards so `ocrPlugin` decouples completely from `imageInspector` and `pdfInspector` while enriching both images (disk and in-memory/archive entries) and scanned PDFs under `-m --ocr`.
- Unified typed `image.Image` `ToggleOverlay` handling in `imageview.RunViewer` (enabling `b` OCR bounding boxes on visual PDF pages as well as images), preserved active visual PDF pages across `P` Plugins drawer toggles, routed `FILELENS_PICGREP` through pure `config.Parse`, and replaced sequential subprocess pipe reads in `internal/ocr` with concurrent bounded writers.
- Updated `AGENTS.md`, `README.md`, `man/filelens.1`, `wiki/architectures/inspectors-and-navigation.md`, `wiki/architectures/supported-files.md`, `wiki/operations/keybindings.md`, and `wiki/prologue/plans-and-safeguards.md`.

## [2027-01-01] ingest | Add picgrep-backed OCR plugin for images and scanned PDFs

- Added `internal/ocr` (`picgrep --json --no-auto-install` runner, reading-order line reconstruction, 9 `@region` frame anchors, and 2px emerald bounding-box drawing) and `internal/plugin/builtins/ocr_plugin.go`.
- Enabled `o` searchable OCR text pager and `b` bounding-box overlay in the image viewer, `o` page OCR in PDF text and visual PDF views, and `--ocr` (`FILELENS_OCR`, `FILELENS_PICGREP`) in `--cat` and `-m` / `--json` modes.
- Updated `wiki/prologue/repo-map.md`, `wiki/architectures/inspectors-and-navigation.md`, `wiki/architectures/supported-files.md`, `wiki/operations/keybindings.md`, `wiki/operations/install-and-upgrade.md`, `AGENTS.md`, `README.md`, and `man/filelens.1`.

## [2027-01-01] ingest | Add PluginHost, P Plugins drawer, and XDG config.json persistence

- Added `internal/plugin` (`Host`, narrow opt-in capability interfaces, atomic `0600` `~/.config/filelens/config.json` persistence, `--list-plugins` / `--plugins`, and the grouped `P` Plugins & Mods drawer) and registered all built-in inspectors, transforms, and media helpers in `internal/plugin/builtins`.
- Unified format and transform dispatch across `cmd/filelens/main.go`, `cmd/filelens/interactive.go`, `internal/pager`, `internal/image`, `internal/pdf`, and `internal/meta`.
- Updated `wiki/prologue/repo-map.md`, `wiki/architectures/inspectors-and-navigation.md`, `wiki/architectures/security-and-self-upgrade.md`, `wiki/operations/keybindings.md`, `AGENTS.md`, `README.md`, and `man/filelens.1`.

## [2026-12-16] ingest | Document code-reduction experiment insights and lessons

- Added Lesson 11 (code-reduction experiment insights on vendored `gopdf` surface area, embedding `*code.Language`, shared TUI helpers, and binary-size vs. source-size effects) to `wiki/incidents/lessons-learned.md`.

## [2026-12-15] ingest | Document Go patch-tracking lesson for CI govulncheck

- Added Incident 10 (`govulncheck` failing on stale cached Go patch version in CI) to `wiki/incidents/lessons-learned.md`, documenting why `actions/setup-go` needs `go-version: "1.27.x"` together with `check-latest: true`.

## [2026-12-08] ingest | Add manual refresh (r) and deleted-ancestor recovery

- Added `r` reload in `internal/pager/pager.go` (reloads from disk, clamps `topLine`, keeps cached copy with warning if file/ancestor is deleted).
- Added `r` refresh and `NearestExistingDir` in `internal/fsnav/fsnav.go` and `cmd/filelens/interactive.go` so deleting a directory or an ancestor 5+ levels up walks cleanly to the nearest existing folder.
- Updated `wiki/operations/keybindings.md` and `?` help overlays.

## [2026-12-07] ingest | Move keybindings into wiki and remove docs/ directory

- Moved `docs/KEYBINDINGS.md` to `wiki/operations/keybindings.md` and registered it in `wiki/index.md` and `README.md`.
- Moved `docs/filelens.1` to `man/filelens.1` and updated `Makefile`, `.goreleaser.yaml`, `.gitignore`, and `wiki/prologue/repo-map.md`.
- Removed the `docs/` directory.

## [2026-12-07] ingest | Add draft plan for folder graph JSON output

- Added `wiki/architectures/folder-graph-json.md` (`lifecycle: planned`, `status: draft`) detailing one-shot directory graph JSON output (`--graph`), bounded `--peek`, `-m` metadata enrichment, safety limits, and open questions for review.
- Registered the draft page in `wiki/index.md`.

## [2026-12-07] ingest | Document large-directory/large-file scaling optimizations and stress benchmarks

- Updated `wiki/architectures/pager-and-buffer.md` with sparse `64`-line stride indexing (> `64 MiB`), instant-open `4 MiB` prefix + cancellable background `mmap` indexer, and bounded `lang.Cache.StateAt` (`50,000`-line cap).
- Updated `wiki/architectures/inspectors-and-navigation.md` with zero-`stat` `Siblings()`, lazy per-row `stat` in `ListDir` (> `1,000` entries), and cached `lowerName`.
- Updated `wiki/prologue/plans-and-safeguards.md` with scaling safeguards and verified stress/idle-CPU benchmarks (`20k` files, `66 MiB` instant open, `100 MiB` sparse throughput, `0%` idle CPU).

## [2026-12-07] ingest | Add --icons (auto/nerd/unicode/none), symlink targets, scrolloff, and icon decision record

- Added `internal/term/icons.go` and `--icons` / `FILELENS_ICONS` config.
- Wired icons, symlink `-> target` display, `scrolloff=4`, and empty/no-match messages into `fsnav` and `archive`, plus rounded Nerd Font status pills in `pager`.
- Added decision record `wiki/decisions/optional-icons-without-embedded-font.md` and updated `wiki/index.md`, `README.md`, and `docs/filelens.1`.

## [2026-12-07] ingest | Add Shell, YAML, Python, TS/JS/p5.js, Java, Processing, CSS, Nix, and RPM Spec lexers

- Added compact table-driven language pack in `internal/lang/code/` and registered all 10 new languages in `internal/lang/all/all.go`.
- Updated `wiki/architectures/supported-files.md` and `README.md`.
- Added centralized custom themes roadmap to `wiki/prologue/plans-and-safeguards.md`.

## [2026-12-07] ingest | Document Yazi-inspired UI/UX polish (help overlay, OSC 52 copy, spot popup, colors)

- Added shared `internal/term/overlay.go` (`RenderOverlay`, `CopyOSC52`, `ShortPath`, `ColorPerm`, `HighlightSubstring`).
- Added `?` help overlay and `y` OSC 52 copy across all interactive views, `i` metadata spot popup and colorized rows in `fsnav`, and segmented status bar + `[i/N]` search counter in `pager`.
- Updated `README.md`, `docs/filelens.1`, and `wiki/architectures/inspectors-and-navigation.md`.

## [2026-12-07] ingest | Sync wiki and AGENTS.md with v0.3.1 refactor and PDF loop incident

- Updated `wiki/prologue/repo-map.md` and `AGENTS.md` for `cmd/filelens/interactive.go` and unified `nav.BrowseAction`.
- Updated `wiki/architectures/inspectors-and-navigation.md` with EPUB reader, `internal/pdf/gopdf`, unified `nav.BrowseAction`, and directory cursor retention.
- Added Incident 9 (PDF stream infinite loop) to `wiki/incidents/lessons-learned.md`.

## [2026-12-06] ingest | Add EPUB reader, word wrap, resource guards, and migrate docs into wiki

- Added `wiki/architectures/supported-files.md` (migrated from `docs/SUPPORTED_FILES.md`, updated with EPUB books, word wrap, and resource guards).
- Added `wiki/prologue/plans-and-safeguards.md` (migrated from `docs/PLANS.md`, updated with implemented `internal/guard` safeguards and planned HEIC reader).
- Updated `wiki/index.md`, `wiki/prologue/repo-map.md`, and `wiki/architectures/modular-languages.md`.

## [2026-12-04] ingest | Initial FileLens wiki documentation

- Populated `wiki/prologue/repo-map.md` with module map and build commands.
- Added architecture pages: `pager-and-buffer`, `modular-languages`, `inspectors-and-navigation`, `security-and-self-upgrade`.
- Added decision record `raw-term-and-custom-lexers`, incident record `lessons-learned`, and runbook `release-and-testing`.
- Removed scaffolded `example-architecture.md` and `example-decision.md` placeholders.

## [2026-12-04] ingest | CSV Unicode table upgrade and PDF viewer

- Upgraded `internal/lang/csv` to align Unicode box-drawing tables using `rivo/uniseg` display widths and enabled table view by default (`--csv-table`, toggle with `t`).
- Added `internal/pdf` for pure-Go PDF text/metadata extraction and optional `pdftoppm`/`mutool` visual page rendering (`v` toggle).
- Updated `wiki/prologue/repo-map.md`, `wiki/architectures/inspectors-and-navigation.md`, `README.md`, and `docs/SUPPORTED_FILES.md`.

## [2026-12-04] ingest | Document v0.2.1–v0.2.2 fixes, scale modes, and install/upgrade runbook

- Updated `wiki/architectures/inspectors-and-navigation.md` with CSV Unicode tables, PDF `pdfinfo`/`pdftotext` fallback, and `fit`/`wide`/`orig` (`z`) scale modes.
- Updated `wiki/incidents/lessons-learned.md` with incidents 7 (Kitty aspect-ratio stretching) and 8 (AES/XRef PDF 1.7 fallback).
- Added `wiki/operations/install-and-upgrade.md` covering installation, optional `poppler`/`mupdf` setup, clipboard copying, self-upgrade, and supply-chain hardening.
