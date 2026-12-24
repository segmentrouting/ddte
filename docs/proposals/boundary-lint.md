# Proposal: DDTE and platform boundary lint rule

Status: built (the depguard rule covers production code; DDTE tests that start the platform move out with sub-project 25). Roadmap sub-project 26; target release: now. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

A lint rule, run by `make lint` and CI, that fails when a DDTE package imports a platform package, as the HLD's "DDTE and the platform" section requires. The classification of every `internal/` and `cmd/` package as DDTE, platform or shared is part of the work; packages that mix both are listed with a proposed split and are refactored in later changes.

## Depends on

None.

## Acceptance criteria

A DDTE package that imports a platform package fails `make lint`; the current tree passes; `AGENTS.md` lists the directories on each side.
