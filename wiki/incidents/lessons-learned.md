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
  - file: internal/term/overlay.go
  - file: internal/term/keys.go
  - file: internal/nav/nav.go
  - file: internal/image/image.go
  - file: internal/pdf/pdf.go
  - file: internal/pdf/gopdf/page.go
  - file: internal/lang/code/code.go
  - file: internal/lang/golang/golang.go
  - file: internal/buffer/buffer.go
  - file: internal/upgrade/upgrade.go
  - file: internal/heic/heic.go
  - file: internal/ocr/ocr.go
  - file: internal/plugin/builtins/ocr_plugin.go
  - file: .github/workflows/release.yml
  - file: .github/workflows/ci.yml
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

## 10. `govulncheck` Failing on Stale Cached Go Patch Version in CI

- **Symptom**: The scheduled `Go Vulnerability Check` job failed with 4 Go standard library CVEs (`GO-2026-7052`, `GO-2026-7051`, `GO-2026-7049`, `GO-2026-7038`) fixed in `go1.27.5`, even though local `govulncheck` passed. Updating `go.mod` to `1.27.5` and `actions/setup-go` to `go-version: "1.27.x"` still failed with `go: go.mod requires go >= 1.27.5 (running go 1.27.4; GOTOOLCHAIN=local)`.
- **Root Cause**: Two issues combined:
  1. `go-version-file: go.mod` pinned CI to an exact patch version (`1.27.4`), and Dependabot does not bump the `go` directive in `go.mod`.
  2. `actions/setup-go` defaults to `check-latest: false`, so it picked the older `1.27.4` cached on the runner instead of fetching `1.27.5`.
- **Fix**: Updated `go.mod` to `1.27.5`, changed all `actions/setup-go` steps in `ci.yml`, `release.yml`, and `fuzz.yml` to `go-version: "1.27.x"`, and set `check-latest: true`.
- **Rule**: Track `<major>.<minor>.x` with `check-latest: true` in `actions/setup-go` so CI and releases always pick up the latest Go security patch.

## 11. Code-Reduction Experiment: Vendored Code, Shared Lexers, and TUI Primitives

- **Context**: A targeted code-reduction experiment (PR `#6`) removed **1,185 net non-test Go lines (−6.0%)** across 20 files without changing behavior or tests (`make test`, `make lint`, and `make build` stayed green).
- **Insights**:
  1. **Vendored libraries carry large dead surface area**: `internal/pdf/pdf.go` only calls `NewReader`, `Trailer`, `NumPage`, `Page`, and `Page.GetPlainText`. Trimming unreachable layout, outline, and column/row APIs from `internal/pdf/gopdf/` removed `803` lines (`68%` of the total reduction). `internal/pdf/gopdf/name.go` (`4,286` lines, `23%` of non-test Go code) remains the single largest file because `dictEncoder.Decode` requires the full Adobe glyph-name table.
  2. **Reuse the shared table-driven lexer**: `internal/lang/golang/golang.go` duplicated the C-style lexer already in `internal/lang/code/code.go`. Embedding `*code.Language` removed `140` lines while keeping Go import `FindLinks` intact.
  3. **Centralize repeated TUI primitives**: Full-width status/header bars (`term.WriteBar`), empty-list messages (`term.WriteEmptyBody`), and quit/sibling/parent key dispatch (`nav.MatchBrowseKey`) were duplicated across `fsnav`, `archive`, `audio`, `image`, `pdf`, and `pager`. Extracting them removed `139` net lines and prevents keybinding drift.
  4. **Source reduction vs. binary size**: Go's linker already strips unreachable functions, so removing dead vendored code mainly reduces audit and maintenance cost, while deduplicating reachable TUI and lexer code directly shrinks the compiled binary (`−16,384` bytes).
- **Rule**: When vendoring a parser, trim unused exported APIs immediately; when adding a language or interactive view, reuse `internal/lang/code`, `term.WriteBar`, `term.WriteEmptyBody`, and `nav.MatchBrowseKey` instead of duplicating boilerplate.

## 12. `gosec` G115 in Binary Parsers and CI vs. Release Divergence

- **Symptom**: After tagging `v0.9.1` (`e4a736e`), the `Release` workflow passed while `CI` (`53167875685`) failed in `ci / security` with 7 `gosec` `G115` (CWE-190) findings in `internal/heic/heic.go` (`uint64 -> int64`, `int64 -> uint64`, `uint64 -> int`, `uint64 -> uint32`).
- **Root Cause**: `release.yml` runs `govulncheck`, race tests, fuzz gates, and GoReleaser, while `ci.yml` (via `ramayac/go-ci`) also runs `gosec`. Cutting a tag before `CI` completes on `main` can publish a release while static security checks are red.
- **Fix**: Replaced unguarded conversions in `internal/heic/heic.go` (`39f5848`) with explicit `math.MaxInt64` / `math.MaxInt` checks, kept EXIF offset/length math in `int64` bounded by `fileSize` and `maxExifBytes`, and widened `targetID` (`uint64(targetID)`) instead of truncating `itemID` to `uint32` — zero `#nosec` suppressions needed.
- **Rule**: In binary container parsers, guard narrowing conversions with `math.MaxInt*` and widen comparison operands instead of truncating. Wait for `CI` (`ci / security`) on `main` to turn green before tagging a release.

## 13. PR `#15` (`feat/ocr-plugin`) Engineering Insights

- **Context**: PR `#15` (`2ad0e7e`, `v0.9.0`, 29 files, `+2,333 / -427`) shipped the `picgrep`-backed OCR plugin for images and scanned PDFs, plus 14 review/hardening commits.
- **Insights**:
  1. **Decouple optional capabilities with narrow interfaces**: Adding `CatOverridePlugin` and `meta.EnrichTarget` let `ocrPlugin` stay independent of `imageInspector` and `pdfInspector` while enriching both disk and in-memory/archive entries under `-m --ocr`.
  2. **Drain subprocess pipes concurrently**: Sequential stdout/stderr reads on external tools (`picgrep`) can deadlock when a pipe buffer fills; concurrent bounded writers avoid hangs without dropping diagnostics.
  3. **Test against poppler-free runners**: CI runners lack `pdftoppm`/`pdftotext`/`picgrep`. Keeping the PDF `o` action registered (and surfacing a clear hint when tools are absent) prevents conditional test failures and broken help overlays.
  4. **Target `linux/amd64` only for personal releases**: Dropped `darwin` from `.goreleaser.yaml` and `release.yml` to conserve free-tier GitHub Actions minutes and match the active runner environment.
- **Rule**: Route optional external-tool env vars through `config.Parse`, drain subprocess stdout/stderr concurrently with bounded buffers, and keep viewer keybindings registered regardless of optional binary availability.
