# FileLens Plans and Safeguards

This document records upcoming features and technical plans to prevent infinite loops, high CPU usage, and high RAM usage.

---

## 1. HEIC Image Reader Plan

### Background
`.heic` files use the ISO Base Media container (`ftyp` box) with H.265 (HEVC) compressed image tiles and EXIF metadata. Go's standard `image` package does not decode HEVC.

Because `filelens` builds static `CGO_ENABLED=0` binaries for 64-bit Linux and macOS, we avoid CGo bindings to `libheif`.

### Implementation Options

1. **Option A — Pure-Go Decoder**
   - Use a pure-Go HEIF/HEVC library (such as `github.com/gen2brain/heic` or `github.com/go-images/heif`) registered with `image.Decode`.
   - Works out of the box on Linux and macOS, including inside `.zip` archives.
   - Trade-off: larger binary size and slower decoding on 48 MP photos.

2. **Option B — Pure-Go Metadata + External Pixel Tool (Recommended)**
   - Parse ISO BMFF boxes (`ftyp`, `meta`, `ispe`, `Exif`) in ~150 lines of pure Go with zero dependencies.
   - `fl -m` and `--json` show width, height, and EXIF tags instantly.
   - For pixel rendering, convert to PNG/JPEG in a temp file via `sips` (built into macOS) or `heif-convert` / `heif-dec` (`libheif-examples` on Linux).
   - Trade-off: Linux users must install `libheif-examples` for visual display.

### Files to Update
- `internal/image/image.go`: Detect `ftyp` + `heic`/`heix`/`hevc`/`mif1` in `SniffFormat` and decode to `image.Image` before Kitty or half-block rendering.
- `internal/meta/meta.go`: Extract dimensions and EXIF tags for `-m`, `--json`, and the `m` metadata overlay.
- `docs/SUPPORTED_FILES.md` and `wiki/`: Document `.heic` support and optional tools.
- Unit tests: Synthetic `ftyp`/`ispe` box tests and decode tests.

---

## 2. Detecting and Preventing Infinite Loops, High CPU, and High RAM

### Existing Protections
`filelens` already enforces these bounds:
- **Gzip & FIFO reads** (`internal/buffer/buffer.go`): `MaxGzipBytes` (`64 MiB`) and `MaxNonRegularBytes` (`64 MiB`).
- **Directory & archive entry counts** (`internal/fsnav`, `internal/archive`): `MaxEntries` (`100,000`).
- **Zip entry preview** (`internal/archive/zip.go`): `maxEntryReadBytes` (`32 MiB`).
- **Hex dump** (`internal/hex/hex.go`): `maxPreviewBytes` (`1 MiB`).
- **PDF pages** (`internal/pdf/pdf.go`): `maxPDFTextPages` (`500`).
- **Self-upgrade downloads** (`internal/upgrade/upgrade.go`): `maxDownloadSize` (`50 MiB`), `maxExtractedSize` (`100 MiB`), and `30s` HTTP timeouts.

### Planned Safeguards

#### A. Prevent High RAM Usage
1. **Soft Heap Limit (`runtime/debug.SetMemoryLimit`)**
   - Set a default soft memory limit (for example `512 MiB`, configurable via `FILELENS_MEM_LIMIT`) at startup in `cmd/filelens/main.go`.
   - Go's garbage collector will work harder to keep heap usage under this target instead of exhausting system RAM.
2. **Image Pixel-Bomb Guard (`image.DecodeConfig`)**
   - Call `image.DecodeConfig` before `image.Decode` in `internal/image` and `internal/meta`.
   - Reject or skip full decode if `Width * Height * 4` exceeds a safe pixel budget (for example `100` megapixels / `400 MiB` RGBA). A small 50 KB PNG or WebP can otherwise expand into gigabytes of RAM.
3. **Transformer Size Caps**
   - Cap input size (for example `16 MiB`) before running full-buffer formatters such as JSON pretty-print, CSV table alignment, and Mermaid rendering.

#### B. Prevent Infinite Loops and High CPU Usage
1. **Subprocess Timeouts (`exec.CommandContext`)**
   - Run all external tools (`pdfinfo`, `pdftotext`, `pdftoppm`, `mutool`, `sips`, `heif-convert`) with a bounded `context.WithTimeout` (5–10 seconds) so a hung child process cannot freeze the UI.
2. **Parser Cancellation and Iteration Budgets**
   - Pass `context.Context` and hard iteration caps into custom lexers and interpreters (such as PostScript token loops in `internal/pdf/gopdf`).
   - Note: A timeout on a caller goroutine is **not** enough by itself. If the parser goroutine does not check `ctx.Done()` or a step counter, it keeps spinning at 100% CPU in the background.
3. **Stall & CPU Watchdog (`--debug` / `runtime/metrics`)**
   - Run a lightweight background check during long parse operations using `runtime/metrics` (`/cpu/classes/user:cpu-seconds` and heap bytes).
   - If a parse step runs longer than 5 seconds without progress, log a warning and dump active goroutine stacks via `runtime/pprof.Lookup("goroutine").WriteTo(...)` when `--debug` is enabled.
4. **Fuzz Every File Parser in CI**
   - Add Go fuzz targets (`go test -fuzz`) for `pdf.Parse`, `meta.Extract`, `archive.FromBytes`, `csv.Transform`, and `markdown.RenderMermaid` in `.github/workflows/fuzz.yml`.
   - Go's fuzzer fails on any input that hangs or panics, which catches infinite loops before release.
