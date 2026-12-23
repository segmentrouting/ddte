# Proposal: Bandwidth registry and group registry

Status: scope only. Roadmap sub-project 20; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

The two v1.0 platform services that hold shared state. The bandwidth registry (the design's reservation ledger) tracks reservable bandwidth per link and grants reservations atomically across every link of a path in one database transaction, with priorities 0 to 7 and preemption with notice, atomic resize, make-before-break moves that do not charge shared links twice, scheduled reservations, admit-only requests, and optional partitioning with a synchronous standby. The group registry (the design's group coordinator) designates one TE agent per association group, the first agent to ask when none is designated, and relays other agents' requests to it. Durable state lives in the platform's Postgres database.

## Depends on

Sub-project 19 (the API proposal and its `api/` change, first); WP5 for the platform database and the operator API.

## Acceptance criteria

A reservation succeeds on every link of its path or fails on all of them; a refusal names the links and their available bandwidth; a lower-priority reservation is preempted with notice; a resize is atomic; two agents asking for the same association group are given the same designated TE agent; every behavior has table-driven tests against Postgres in CI.
