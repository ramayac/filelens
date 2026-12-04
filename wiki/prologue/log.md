---
id: log
title: Wiki Log
lifecycle: current
description: "Append-only timeline of wiki maintenance activity."
---
# Wiki Log

Append-only timeline of wiki maintenance activity.

## [2026-12-04] ingest | Initial FileLens wiki documentation

- Populated `wiki/prologue/repo-map.md` with module map and build commands.
- Added architecture pages: `pager-and-buffer`, `modular-languages`, `inspectors-and-navigation`, `security-and-self-upgrade`.
- Added decision record `raw-term-and-custom-lexers`, incident record `lessons-learned`, and runbook `release-and-testing`.
- Removed scaffolded `example-architecture.md` and `example-decision.md` placeholders.

## [2026-12-04] ingest | CSV Unicode table upgrade and PDF viewer

- Upgraded `internal/lang/csv` to align Unicode box-drawing tables using `rivo/uniseg` display widths and enabled table view by default (`--csv-table`, toggle with `t`).
- Added `internal/pdf` for pure-Go PDF text/metadata extraction and optional `pdftoppm`/`mutool` visual page rendering (`v` toggle).
- Updated `wiki/prologue/repo-map.md`, `wiki/architectures/inspectors-and-navigation.md`, `README.md`, and `docs/SUPPORTED_FILES.md`.
