---
id: release-and-testing
title: Testing and Release Runbook
type: runbook
lifecycle: current
description: "Step-by-step verification, TDD bug-fix workflow, fuzzing, and hardened release procedure."
sources:
  - file: Makefile
  - file: .goreleaser.yaml
  - file: .github/workflows/ci.yml
  - file: .github/workflows/fuzz.yml
  - file: .github/workflows/release.yml
  - file: test/e2e/e2e_test.go
tags:
  - runbook
  - testing
  - release
related:
  - security-and-self-upgrade
  - lessons-learned
---
# Testing and Release Runbook

## Bug-Fix Workflow (TDD)

1. Write a failing unit test or real-binary PTY E2E test (`test/e2e/e2e_test.go`) that reproduces the reported bug.
2. Run the test and confirm it fails for the expected reason.
3. Apply the minimal fix.
4. Re-run the targeted test and the full uncached test suite to confirm green.

## Local Verification Commands

```bash
gofmt -s -w .
go vet ./...
go test -count=1 ./internal/... ./test/e2e/...
go test -fuzz=FuzzParseArgs -fuzztime=15s ./internal/config
```

When `gopls` is available, run diagnostics on modified Go files and confirm zero errors.

## Cutting a Release

1. Verify `git status` is clean and all unit and PTY E2E tests pass on `main`.
2. Create an annotated semver tag and push it:
   ```bash
   git tag -a v0.x.y -m "Release v0.x.y"
   git push origin v0.x.y
   ```
3. Monitor `.github/workflows/release.yml`:
   - `step-security/harden-runner` audits egress.
   - `go mod verify` and `govulncheck ./...` check dependencies and reachable vulnerabilities.
   - `CGO_ENABLED=1 go test -race ./internal/... ./test/e2e/...` runs all tests with the race detector.
   - GoReleaser builds 64-bit Linux and macOS `.tar.gz` archives (`amd64`, `arm64`) and `checksums.txt`.
   - `sha256sum -c checksums.txt` verifies every archive before completion.
   - On public repos, `actions/attest-build-provenance` signs SLSA build provenance automatically.
4. Verify the published assets:
   ```bash
   gh release view v0.x.y --json tagName,assets --jq '{tag: .tagName, assets: [.assets[].name]}'
   ```
