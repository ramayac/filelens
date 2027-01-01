---
id: index
title: Wiki Index
lifecycle: current
description: "Catalog of all FileLens wiki pages with one-line descriptions."
---
# Wiki Index

## Prologue

- [README.md](README.md) | Purpose, rules, and shell-first navigation.
- [prologue/schema.md](prologue/schema.md) | Required structure and maintenance contract.
- [prologue/phases.md](prologue/phases.md) | Phase rollout plan.
- [prologue/repo-map.md](prologue/repo-map.md) | Current repo architecture and build path.
- [prologue/plans-and-safeguards.md](prologue/plans-and-safeguards.md) | Implemented CPU/RAM/loop safeguards, HEIC reader, parser fuzzing, and planned custom themes.
- [prologue/log.md](prologue/log.md) | Append-only timeline of wiki maintenance.

## Operations

- [operations/ingest.md](operations/ingest.md) | How to absorb a repo change into the wiki.
- [operations/query.md](operations/query.md) | How to answer questions from the wiki first.
- [operations/lint.md](operations/lint.md) | How to health-check and repair wiki drift.
- [operations/release-and-testing.md](operations/release-and-testing.md) | TDD bug-fix workflow, verification commands, and hardened release runbook.
- [operations/install-and-upgrade.md](operations/install-and-upgrade.md) | Installation, optional PDF tools, clipboard copying, self-upgrade, and hardening checklist.
- [operations/keybindings.md](operations/keybindings.md) | Interactive keybindings for pager, search, directory browser, browse mode, and format toggles.

## Architectures

- [architectures/pager-and-buffer.md](architectures/pager-and-buffer.md) | Zero-GC line index, 4 MiB mmap threshold, single TTY key reader, and ANSI renderer.
- [architectures/modular-languages.md](architectures/modular-languages.md) | Explicit language registry, checkpoint cache, capability interfaces, and 12 built-in modules.
- [architectures/inspectors-and-navigation.md](architectures/inspectors-and-navigation.md) | Read-only ZIP/ISO/image/audio/torrent inspectors, metadata mode, link history, and Browse Mode.
- [architectures/supported-files.md](architectures/supported-files.md) | Complete reference of text, code, book, media, archive, and binary formats.
- [architectures/security-and-self-upgrade.md](architectures/security-and-self-upgrade.md) | DoS protections, 12-factor config, and fail-closed self-upgrade flow.
- [architectures/folder-graph-json.md](architectures/folder-graph-json.md) | One-shot directory graph JSON output (`--graph`) with metadata and peeks for AI agents.

## Decisions

- [decisions/raw-term-and-custom-lexers.md](decisions/raw-term-and-custom-lexers.md) | Why FileLens uses golang.org/x/term and custom lexers instead of Bubbletea and Chroma.
- [decisions/optional-icons-without-embedded-font.md](decisions/optional-icons-without-embedded-font.md) | Why FileLens uses --icons=auto|nerd|unicode|none without embedding a .ttf font.

## Incidents and Lessons Learned

- [incidents/lessons-learned.md](incidents/lessons-learned.md) | Resolved bugs, root causes, and permanent engineering rules from FileLens development.
