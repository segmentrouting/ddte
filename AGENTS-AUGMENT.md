# AGENTS-AUGMENT.md — Harness & Execution Rules

This file augments `AGENTS.md` with execution, cost, delegation, and verification rules for large-codebase work. Follow `AGENTS.md` for repository invariants, architecture, and build/test commands.

## 1. Cost & Context Hygiene
- **Read before editing, search before reading:** Locate symbols, definitions, and call sites via search/LSP/AST tools first. Open full files only when needed for context or editing.
- **Avoid whole-repo or broad log dumps:** Filter test output, stack traces, and command logs to relevant lines; summarize large outputs rather than pasting raw walls of text.
- **Keep edits surgical:** Modify only files and functions required by the active task. Do not reformat unrelated code, rename untouched symbols, or refactor adjacent modules unless requested.
- **Stop after two failed attempts on the same approach:** If a fix or build fails twice for the same underlying reason, stop guessing, summarize what was tried and what failed, and state a new hypothesis or ask for guidance.
- **Prepare clean phase handoffs:** At the end of a major step or milestone, provide a concise handoff note (completed changes, files touched, test status, open risks/next step) so work can continue cleanly in a fresh context window.

## 2. Planning & Scope Control
- **Plan before non-trivial edits:** For changes spanning multiple files, new modules, public APIs/schemas, or concurrency/state flows, write a brief plan first covering:
  1. Target files and affected interfaces
  2. Edge cases and failure modes
  3. Verification steps
- **Lock scope before coding:** Execute the agreed slice without expanding into speculative features or sweeping cleanups. Flag follow-up improvements separately instead of bundling them into the current diff.
- **Surface ambiguities early:** If requirements, contracts, or trade-offs conflict with existing code or `AGENTS.md`, state the conflict clearly before making broad edits.

## 3. Sub-Agent Rules
- **Delegate independent work only:** Use sub-agents for parallel read-only exploration (codebase mapping, pattern checks, log analysis) or isolated tasks with well-defined file boundaries.
- **Keep `smol` / fast models for exploration:** Use lightweight sub-agents for search, reconnaissance, and boilerplate checks; reserve heavy reasoning for synthesis, design, and tricky debugging.
- **Never overlap write ownership:** Do not assign two sub-agents to edit the same file or tightly coupled module simultaneously. Have a single coordinator integrate changes and run final checks.
- **Require structured sub-agent reports:** Instruct sub-agents to return concise findings with exact file paths, symbol names, and observed evidence—not long narrative summaries.

## 4. Verification Standards
- **Test the narrowest relevant scope first:** Run targeted unit tests, package tests, typechecks, or linters for touched code before running broader suites.
- **Never claim success without fresh verification:** Do not report a task complete, fixed, or passing unless the relevant checks ran *after* the final edit and succeeded.
- **Match verification to risk:**
  - *Logic/bug fixes:* Add or update a regression test that reproduces the failure mode and passes after the fix.
  - *API/schema/contract changes:* Check callers, serialization/deserialization, and integration/contract tests.
  - *Config/build/tooling changes:* Verify clean build/run behavior end to end.
- **Report remaining gaps explicitly:** If full integration tests, external services, or hardware/environment checks could not be run, state exactly what was verified and what remains untested.

## 5. DDTE-Specific Rules
- **One work package per task:** Scope is the work package named in the prompt. Do not start the next one; list follow-ups in the handoff.
- **API changes go first and alone:** Change protos in `api/`, regenerate, and get approval before changing any consumer. Never change a proto's meaning without asking.
- **One writer per directory:** Sub-agents may explore anything, but only one agent writes to a given component directory (for example `internal/topology/` or `cmd/ddte-te-agent/`) at a time. The coordinator owns all changes to `api/`, `go.mod` and shared `pkg/` packages.
- **Handoffs are committed:** Put the handoff note in the PR description, and in `docs/handoffs/` when a work package ends. When a milestone ships, its handoffs move to `docs/archive/<milestone>-handoffs/`; keep only the ones that are still used (a live lab checklist, for example) in `docs/handoffs/`.
- **Datasets stay out of context:** Use `lab/datasets/*/manifest.yaml`, the dataset READMEs and targeted queries; never load whole dataset files into context.
- **Lab checks are reported, not assumed:** If containerlab or end-to-end tests were not run, say so in the handoff.
