# WP6 part a handoff: prefix resolution

Branch `wp6a-agent-core`. First of three WP6 changes. The design for all of WP6 is `docs/proposals/wp6-wan-te-agent.md`, included in this PR for review. No proto changed here; the `ConstraintProfile.exact` field the proposal asks for is its own api PR (#23).

## What was built

- `pkg/graph`: the graph now holds the IGP prefixes and their advertisements, and `Graph.Lookup(prefix)` returns the longest advertised prefix covering it and the routers that advertise it. Prefix and advertisement elements may arrive in any order and are joined at lookup. Point-to-point link prefixes and SRv6 locators never match (they are not destinations or source networks). A router that only re-advertises a prefix between IS-IS levels is ignored when any router originates it. BGP advertisements are not indexed. A prefix whose only advertisers are unknown routers falls through to a shorter covering prefix.
- `internal/wante.Resolver`: `Source(addr)` gives the attachment router for an endpoint's source address; `Destination(d)` resolves an address, a prefix or a service name (a static map, as the brief says). Input is validated at the boundary: malformed addresses, unspecified, multicast, loopback, link-local and zoned addresses are `ErrInvalid`; IPv4-mapped IPv6 is treated as IPv4. The result's `Prefix` is the advertised prefix, which is what the endpoint installs its route for.

## How the acceptance criteria are met

This part has no brief criterion of its own; it is the resolution step of "request" in the Endpoint API session. Evidence: table tests for 20 destination cases and the source cases, graph tests for longest-prefix match, class filtering, originator preference, fall-through, anycast, changes arriving in any order and removal, and a dataset test that every advertised loopback and ordinary prefix of srv6-labs-22 resolves to a router.

Mutation checks, 17, all caught after two additions (a router in two IS-IS levels counts once; a zoned global address is refused). One equivalent survivor: the per-length counters only skip empty lengths, so not decrementing them costs lookups and changes no answer.

## Decisions the brief did not specify

In `docs/open-questions.md`:
- Link prefixes and locators do not match; originators win over re-advertisers.
- Several routers advertising a matched prefix are returned together (anycast); the agent picks the cheapest in 6b.

## Open questions for you (also at the end of the proposal)

1. Is `ConstraintProfile.exact` (PR #23) the right way to ask for compliance exactness, or a per-request field?
2. Do you agree that tier 3 and group requests answer `UNIMPLEMENTED` in v0.1 and that no backup path is returned (the disjoint solver is not built)?
3. Is polling the operator API every 30 s for the registry and profiles acceptable for v0.1, or should a watch RPC come first?

## CI results

All passed on PR #24: `lint, test, build`, `integration (postgres)`, `e2e (preflight)` and `changes`; `api (buf, generated code)` was skipped (no api paths changed). PR #23 (the api field) passed all five jobs, including `api` and its `buf breaking` check.
