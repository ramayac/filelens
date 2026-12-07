---
id: lessons-learned
title: Engineering Incidents and Lessons Learned
type: incident
status: resolved
severity: medium
lifecycle: current
description: "Key bugs, root causes, and permanent engineering rules learned while building FileLens."
sources:
  - file: internal/term/term.go
  - file: internal/term/keys.go
  - file: internal/image/image.go
  - file: internal/pdf/pdf.go
  - file: internal/buffer/buffer.go
  - file: internal/upgrade/upgrade.go
  - file: .github/workflows/release.yml
tags:
  - incident
  - lessons-learned
  - terminal
  - security
related:
  - pager-and-buffer
  - inspectors-and-navigation
  - security-and-self-upgrade
  - release-and-testing
---
# Engineering Incidents and Lessons Learned

## 1. Competing Stdin Readers in Nested Views

- **Symptom**: PTY E2E tests for Markdown link navigation and ZIP drill-down hung when pressing `q` after returning from a nested view.
- **Root Cause**: Each `pager.Run` started a new `readKeyLoop` goroutine. When `pager.Run` returned, its goroutine remained blocked inside `tty.In().Read()` and stole the next keypress from the parent view.
- **Fix**: Moved key decoding into one shared `tty.readKeys()` goroutine owned by `term.TTY` (`tty.Keys()`).
- **Rule**: Never call `tty.In().Read()` directly from any view; always read from `tty.Keys()`.

## 2. Ghostty / Kitty Image Overlay Stuck on Screen

- **Symptom**: Opening a `.jpg` from `fl .` on macOS Ghostty displayed the image, but pressing `Home`, `u`, `←`, or `→` left the image stuck over the screen and broke navigation.
- **Root Cause**: Two protocol issues:
  1. `term.ClearScreen` (`\x1b[2J`) does not delete Kitty Graphics Protocol placements.
  2. `EncodeKitty` omitted `q=2` (quiet mode), so Ghostty sent an APC reply (`\x1b_G...;OK\x1b\\`) on stdin, which `ParseKey` split into `KeyEsc` plus raw characters.
- **Fix**: Added `q=2` to `EncodeKitty`, emitted `KittyClearSeq` (`\x1b_Ga=d,d=A,q=2\x1b\\`) before every redraw and via `defer` on exit, and taught `ParseKey` (`skipStringSeq`) to swallow APC/DCS/OSC responses as `KeyNone`.
- **Rule**: Always reproduce terminal bugs with a failing PTY test first, verify the failure, then apply the fix.

## 3. macOS Ghostty Back Navigation (`Alt+Up` vs `Home`)

- **Symptom**: `Alt+Up` did not trigger parent directory navigation reliably on macOS Ghostty.
- **Fix**: Bound `Home` across `pager`, `image`, `audio`, `archive`, and `fsnav` to return to the previous page or parent directory view (while `g` always jumps to the top line).

## 4. `mmap` In-Place Truncation and Async Stdin Aliasing

- **Symptom**: Audit identified a Linux `SIGBUS` hazard if another process truncates an `mmap`'d file in place (`> app.log`) before `fsnotify` reloads it, plus a slice-aliasing race if `Buffer.Line(i)` returns a subslice while async stdin appends.
- **Fix**: Added `MmapThreshold = 4 MiB` (read smaller files directly into memory) and returned a copied byte slice in `Buffer.Line(i)` while `!b.done`.

## 5. Private Repository `404` on Self-Upgrade

- **Symptom**: `fl --upgrade` returned `404` against a private GitHub repository because unauthenticated `/releases/latest` redirects fail on private repos.
- **Fix**: Auto-detected `GITHUB_TOKEN`, `GH_TOKEN`, or `gh auth token` and switched to the GitHub Releases API (`api.github.com/repos/ramayac/filelens/releases/latest` + asset API URLs with `Accept: application/octet-stream`).

## 6. Free-Tier Private Release Pipeline Pitfalls

- **Symptom**: Release `v0.1.0` failed because GoReleaser `sboms:` shelled out to `syft` (not installed on `ubuntu-latest`), and `actions/attest-build-provenance` returns HTTP 403 on private repos under GitHub Free plans.
- **Fix**: Simplified releases to `.tar.gz` archives + verified `checksums.txt` (`sha256sum -c checksums.txt`) for 64-bit Linux and macOS, removed `sboms:`/`nfpms:`, and gated `attest-build-provenance` with `if: github.event.repository.private == false`.

## 7. Kitty Graphics Protocol Aspect-Ratio Stretching

- **Symptom**: Portrait A4/Letter PDFs and images stretched horizontally across the full Ghostty window.
- **Root Cause**: `EncodeKitty` passed both `c=<cols>` and `r=<rows>`. In Kitty Graphics Protocol, setting both parameters forces non-proportional stretching to fill the entire cell grid.
- **Fix**: Implemented `EncodeKittyMode` with three scale modes cycled by `z`: `fit` (passes only `r=` for portrait or only `c=` for landscape), `wide` (passes only `c=`), and `orig` (omits both `c=` and `r=`).

## 8. Modern and AES-Encrypted PDF 1.7 Fallback

- **Symptom**: Opening an AES-encrypted PDF 1.7 caused the pure-Go parser (`dslipak/pdf`) to error, dropping into `[hex]` and silently disabling `v` visual mode. Missing `pdftoppm` on the local machine also produced no feedback on `v`.
- **Fix**: Made `pdfview.Parse` return a valid fallback `Document` on parser errors, added `EnrichFromPoppler` (`pdfinfo` for page count/tags and `pdftotext` for AES text extraction), enabled `v` on all PDFs, and displayed a clear status-bar install hint when `pdftoppm`/`mutool` is absent.

## 9. PDF Stream Infinite Loop (121% CPU Freeze)

- **Symptom**: Opening a PDF with a truncated or malformed `FlateDecode` stream froze `fl` at 100%+ CPU.
- **Root Cause**: Upstream `dslipak/pdf@v0.0.2` removed `panic()` from `buffer.errorf()`, so `buffer.reload()` returned a non-EOF read error without setting `b.eof = true`. `readByte()` returned `'\n'` forever and `readToken()` spun indefinitely.
- **Fix**: Vendored the parser into `internal/pdf/gopdf/`, set `b.eof = true` on any zero-byte read error in `reload()`, added a `2,000,000`-token cap in `Interpret`, added 10-second `exec.CommandContext` timeouts for poppler/mupdf tools, and added `internal/guard` (`FILELENS_MEM_LIMIT` + `--debug` stall watchdog).
- **Rule**: Any custom lexer or stream loop must mark EOF on read errors and enforce an iteration budget.
