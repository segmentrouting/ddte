# Proposal: ddte-registry

Status: scope only. Roadmap sub-project 20; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

`ddte-registry` (`cmd/ddte-registry/`), DDTE's one central service, in the design of `docs/design/registry.md`. It holds, in its own Postgres database, the small durable state TE agents share, and nothing else: the bandwidth registry, the group registry, intent templates and the color map, and a basic policy.

- **Bandwidth registry.** Tracks reservable bandwidth per link and priority and grants reservations atomically across every link of a path in one database transaction, with priorities 0 to 7 and preemption with notice, atomic resize, make-before-break moves that do not charge shared links twice, scheduled reservations, admit-only requests, and optional partitioning with a synchronous standby. It admits against each link's reservable capacity, not measured utilization, so it needs no telemetry database. Where it learns each link's reservable capacity is an open question in `docs/design/registry.md`; this sub-project references it and does not decide it.
- **Group registry.** Designates one TE agent per association group, the first agent to ask when none is designated, and relays other agents' requests to it.
- **Intent templates and the color map.** Serves them to every TE agent. The intent template service that today sits in `ddte-platform` (`internal/operator`) moves here.
- **Basic policy.** Maps identities from mTLS certificates to the intent templates they may use and to their trust tier, from a policy file.

It runs without the platform.

## Depends on

Sub-project 19 (the API proposal and its `api/` change, first); the boundary lint rule (26), so the registry never imports a platform package.

## Acceptance criteria

A reservation succeeds on every link of its path or fails on all of them; a refusal names the links and their available bandwidth; a lower-priority reservation is preempted with notice; a resize is atomic; two agents asking for the same association group are given the same designated TE agent; every agent applies the same intent template for a color; the registry starts and serves with no platform process; every behavior has table-driven tests against Postgres in CI.
