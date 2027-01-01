---
id: install-and-upgrade
title: Installation, Self-Upgrade, and Hardening Runbook
type: runbook
lifecycle: current
description: "How to install FileLens, enable optional visual PDF tools, copy text, run fail-closed self-upgrades, and audit release hardening."
sources:
  - file: README.md
  - file: Makefile
  - file: internal/upgrade/upgrade.go
  - file: internal/upgrade/verify.go
  - file: .goreleaser.yaml
  - file: .github/workflows/release.yml
tags:
  - runbook
  - install
  - upgrade
  - security
related:
  - security-and-self-upgrade
  - release-and-testing
  - lessons-learned
---
# Installation, Self-Upgrade, and Hardening Runbook

## Install with Go

Install the latest release binary with `go install`:

```bash
go install github.com/ramayac/filelens/cmd/filelens@latest
# Optional: create the short 'fl' alias
ln -sf "$(go env GOPATH)/bin/filelens" "$(go env GOPATH)/bin/fl"
```

## Install from Release Archive

FileLens ships static `CGO_ENABLED=0` `.tar.gz` archives for 64-bit Linux (`linux/amd64`) only. For macOS or other architectures, install from source with `go install` or `fl --upgrade --from-source`.

```bash
tar -xzf filelens_<version>_<os>_<arch>.tar.gz
sudo install -m755 filelens /usr/local/bin/filelens
sudo ln -sf /usr/local/bin/filelens /usr/local/bin/fl
```

Or build from source:

```bash
make build
sudo make install
```

## Optional Visual PDF Tools

FileLens extracts PDF text and metadata in pure Go without external tools. To enable visual PDF rendering (`v` key) and `pdftotext` fallback for AES-encrypted PDFs, install `poppler` or `mupdf`:

```bash
# macOS (Homebrew)
brew install poppler
# or: brew install mupdf-tools

# Debian / Ubuntu
sudo apt-get install -y --no-install-recommends poppler-utils
# or: sudo apt-get install -y --no-install-recommends mupdf-tools
```

## Optional Local OCR Tool (`picgrep`)

The built-in `ocr` plugin runs [`picgrep`](https://github.com/sunmodza/picgrep) (`picgrep --json --no-auto-install 'text:/./' <image>`) locally with zero telemetry and zero network calls. Install `picgrep` and preload an OCR pack (`ocr/rapid` or `ocr/english`) to unlock `o` searchable OCR text, `b` bounding boxes, and `--ocr` CLI output:

```bash
brew tap sunmodza/picgrep https://github.com/sunmodza/picgrep
brew install sunmodza/picgrep/picgrep
picgrep setup
```

Set `FILELENS_PICGREP=/path/to/picgrep` if the binary is installed outside `$PATH`.

## Copying Text

1. Mouse capture is off by default. Drag to select text in your terminal and press `Cmd+C` (macOS) or `Ctrl+Shift+C` (Linux).
2. Press `l` to hide line numbers before dragging across multiple lines.
3. When `--mouse` is enabled, hold `Shift` while dragging to select text natively.

## Self-Upgrade Process

Run the fail-closed self-upgrade command:

```bash
fl --upgrade
```

Optional flags:
- `fl --upgrade --require-attestation` — Require `gh attestation verify` to pass (for public repos with SLSA provenance).
- `fl --upgrade --from-source` — Build from the latest verified release tag using `go install`.

For private repositories, `fl --upgrade` automatically detects `GITHUB_TOKEN`, `GH_TOKEN`, or `gh auth token` and downloads through the GitHub Releases API.

## Supply-Chain Hardening Checklist

1. Pin every GitHub Action in `.github/workflows/` to a full 40-character commit SHA.
2. Keep top-level `permissions: {}` and grant minimal job-scoped permissions only.
3. Run `step-security/harden-runner` (`egress-policy: audit`) on release jobs.
4. Run `go mod verify`, `govulncheck ./...`, and `CGO_ENABLED=1 go test -race` before packaging.
5. Verify every release archive against `checksums.txt` with `sha256sum -c checksums.txt`.
6. Gate `actions/attest-build-provenance` with `if: github.event.repository.private == false` so public repos publish SLSA provenance and Free-tier private repos build cleanly.
