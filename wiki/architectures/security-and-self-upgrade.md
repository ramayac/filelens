---
id: security-and-self-upgrade
title: Security Guards and Fail-Closed Self-Upgrade
type: concept
lifecycle: current
description: "Read-only DoS protections, 12-factor CLI rules, supply-chain hardening, and fail-closed self-upgrade."
sources:
  - file: internal/buffer/buffer.go
  - file: internal/config/config.go
  - file: internal/plugin/config.go
  - file: internal/upgrade/upgrade.go
  - file: internal/upgrade/verify.go
  - file: .github/workflows/release.yml
tags:
  - security
  - upgrade
  - supply-chain
related:
  - inspectors-and-navigation
  - lessons-learned
  - release-and-testing
---
# Security Guards and Fail-Closed Self-Upgrade

## Read-Only and DoS Protections

- **Path Mode Validation**: `buffer.ValidatePathMode` rejects device nodes (`/dev/zero`, `/dev/urandom`), sockets, and directories (outside Browse Mode). `/dev/null` opens cleanly as an empty buffer.
- **Bounded Reads**: Gzip decompression, FIFO reads, metadata reads, and interactive media/torrent reads are capped at 64 MiB (`io.LimitReader`).
- **Archive Limits**: ZIP and ISO listings stop at 100,000 entries and display a `[truncated]` indicator. In-memory entry previews cap at 32 MiB.
- **Terminal Escape Safety**: Control bytes are escaped by default so untrusted files cannot inject terminal title or cursor sequences.

## 12-Factor CLI and XDG Plugin Configuration

`internal/config.Parse(args, getenv)` is a pure function. Plugin enable states resolve in `internal/plugin.Host.Sync` with strict precedence: built-in defaults < `~/.config/filelens/config.json` (`$XDG_CONFIG_HOME/filelens/config.json` or `$FILELENS_CONFIG`; set `FILELENS_CONFIG=none` for stateless mode) < environment variables (`NO_COLOR`, `FILELENS_*`) < CLI flags (`--plugins`, `--csv-table`, `--mask-secrets`). Target files remain strictly read-only; FileLens writes `config.json` (`0600`, atomic temp-file rename) only when the user toggles a plugin in the `P` drawer. All errors and `--debug` diagnostics write to `stderr` only.

## Fail-Closed Self-Upgrade (`fl --upgrade`)

`internal/upgrade` updates the binary with zero third-party dependencies:

1. **Tag Resolution**: When `GITHUB_TOKEN`, `GH_TOKEN`, or `gh auth token` is available, it queries the GitHub Releases API (`api.github.com/repos/ramayac/filelens/releases/latest`). Without a token, it reads the `/releases/latest` redirect.
2. **Tag and Downgrade Guard**: Validates strict semver format (`^v?[0-9]+\.[0-9]+\.[0-9]+...$`) and refuses to install a version lower than the running binary (allowing `dev` and `dirty` builds).
3. **SHA-256 Verification**: Downloads `checksums.txt`, matches the `filelens_*_<goos>_<goarch>.tar.gz` asset, streams the archive to disk (50 MiB cap) while computing SHA-256, and aborts on any mismatch.
4. **Provenance Attestation**: When `gh` is installed, runs `gh attestation verify` pinned to `ramayac/filelens/.github/workflows/release.yml`. Fails closed on verification errors, or when `--require-attestation` is set and attestations are unavailable.
5. **Safe Extraction and Atomic Swap**: Rejects path traversal (`..`), absolute paths, NUL bytes, and symlinks inside tarballs; caps extracted size at 100 MiB; resolves symlinks (`fl` -> `filelens`); stages in the target directory (`0o755`); swaps via `os.Rename`.
6. **Post-Swap Check**: Runs `<executable> --version` and fails if it exits non-zero.
