# Proposal: Agent conformance suite

Status: not started. Roadmap sub-project 10; target release: v1.1. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

A black-box test suite, scheduled for v1.1, that any endpoint implementation can run against a DDTE deployment: capabilities, replay, requests, leases, renewal, release, make-before-break replacement and withdrawal, and behavior across server restarts.

## Depends on

WP6.

## Acceptance criteria

The suite runs against the Linux reference agent in CI and passes; each test names the HLD or brief requirement it checks; a deliberately broken agent (for example one that skips replay or breaks before make) fails the matching test; third parties can run it from a published container image.
