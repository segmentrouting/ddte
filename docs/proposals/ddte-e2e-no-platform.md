# Proposal: End-to-end test of DDTE with no platform

Status: scope only. Roadmap sub-project 25; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

An end-to-end test in `lab/e2e/` that runs DDTE without the platform: TE agents taking topology from the recorded feed, `ddte-registry` with its Postgres, a Linux host agent that requests a path and programs seg6, and packet capture confirming the path. It sits beside the existing test with the platform, which stays and keeps the operator-attribute scenario (an operator-defined attribute in an intent template). Both run in CI; the pair shows that DDTE works alone and that DDTE with the platform keeps v0.1's integration.

## Depends on

Sub-projects 24 (recorded feed) and 20 (`ddte-registry`); the Linux lab (WP8).

## Acceptance criteria

The test runs in CI with no platform process, platform database or GoBMP, and fails if a DDTE component needs one. The existing test with the platform still passes, including the operator-attribute scenario.
