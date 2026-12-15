# Proposal: the WAN TE agent (WP6)

Status: draft for review. Author: coding agent. Scope: `cmd/dsdn-wan-te`, `internal/wante`, and the small additions to `pkg/graph` it needs. Sources: the HLD (apps and endpoint interaction model), the v0.1 brief (WP6, rules for encoding, Endpoint API), `api/proto/dsdn/endpoint/v1alpha1`, and the decisions in `docs/open-questions.md`.

## What the agent is

A stateless process that serves `EndpointService` (the `Session` stream and the unary forms) to endpoints. It keeps an in-memory graph (from the topology service's snapshot and change stream), the attribute registry and constraint profiles (from the operator API), and the policy (from the IdentityService). It answers a request by running `pkg/compute`. It keeps per-session state only: installed paths, leases, and the index of which links and nodes each path class uses. Everything is rebuilt from the topology feed and from the endpoints' `Replay`.

## Acceptance criteria (brief, WP6)

Endpoint API session: capabilities, replay, request, lease, renew, release; path-class cache; a topology change pushes replacement paths to affected sessions only; golden path tests pass through the API.

## Shape of the work: three pull requests

| Part | What | Done when |
| --- | --- | --- |
| 6a | `pkg/graph` learns prefixes; `internal/wante` resolves a source address to its attachment node and a destination (address, prefix or service name) to an egress node and a resolved prefix | unit tests over the dataset's prefixes |
| 6b | The agent's session layer: Hello, Welcome, Replay, requests, leases, renew, release, unary RPCs, the identity interceptor, the path-class cache and the lease table | tests over a real gRPC connection; the golden requests that need no exactness input pass through the API |
| 6c | Platform clients (topology stream, registry and profile sync, identity), the path-class index and change push, `dsdn-wan-te` main and config | topology change tests (a link removed in a replay scenario pushes replacements to affected sessions only); a restart test; every golden request through the API against the platform and replay collector in CI |

## Decisions (each is open to change; the first four need a yes)

1. **Exactness reaches the encoder from the request.** A `bandwidth_bps` on a request means `ExactReservation`. Compliance exactness (rule 6 and golden g11) has no source in the API today. I propose one additive field on `ConstraintProfile`, `bool exact = 9`, documented as "the path must be enforced hop by hop: a uN only where it is the only shortest path, and unprotected uAs". It is a separate api PR, opened with this proposal. Without it golden g11 cannot pass through the API.
2. **Trust tiers.** v0.1 serves tier 1 (operator-managed) and tier 2 endpoints with `Srv6Instruction`. Tier 3 (binding SIDs) needs the southbound push to a PE, which is not in v0.1, so a tier-3 principal's path request gets `REASON_UNIMPLEMENTED`. `BindingSidInstruction` is not produced.
3. **No backup path.** `want_backup` is accepted and ignored: disjoint pairs are not in the brief's WP4 row and were not built. The response carries no `backup`, and `achieved_diversity` is `DIVERSITY_NONE`. A later change adds a disjoint solver.
4. **Group requests answer `REASON_UNIMPLEMENTED`**, as the API already says v0.1 agents do.
5. **Bandwidth is not reserved.** `bandwidth_bps` is accepted and only selects reservation-style encoding, as the brief says. Lease renewals take `observed_bps` and ignore it.
6. **Where the agent gets its data** (all through gRPC, as a client of `dsdn-platform`):
   - topology: `GetSnapshot` then `WatchChanges` from the snapshot's sequence plus one, with an `OUT_OF_RANGE` reply meaning "snapshot again";
   - registry and profiles: `ListAttributes` and `ListConstraintProfiles`, polled every 30 s (configurable), since the API has no watch. A change rebuilds the CEL environment and recomputes affected classes;
   - policy: `IdentityService.Authenticate` once per session, `Authorize` per request.
   In dev mode the agent presents an operator-role static token from the environment. In production it would use mTLS with a workload identity; that is not built.
7. **Source and destination resolution.** The source is the address the endpoint declares in `Hello` (or names in the request), checked against the principal, then resolved by longest-prefix match over advertised prefixes to the advertising router (open-questions, "attachment"). A destination address or prefix resolves the same way. A service name resolves through a static map from name to prefix (a config file), as the brief says. If several routers advertise the matched prefix (anycast, or the same prefix in IS-IS Level 1 and Level 2 from one router, which is one router), the agent computes to each and takes the cheapest; ties take the lower router key. `destination_prefix` in the result is the matched advertised prefix, not the address the endpoint asked about.
8. **Path classes.** A class is (first-hop router, egress router, profile, exactness, endpoint capabilities that affect encoding). Endpoints with equal keys share one computation and one entry in the index from links and routers to classes. A topology change recomputes only the classes whose recorded links or routers changed, or, for an added link or router, all classes of the affected algorithm (a new link can improve any path; the index cannot know which). A changed registry, profile or attribute value invalidates classes that use that profile.
9. **Leases.** Default lease 60 s, renew interval 20 s (the proto asks clients to add jitter), both configurable. A session that drops is marked stale and its leases are kept for a cleanup timer (default 120 s); a reconnect with `Replay` inside it restores them, and otherwise they are released. A renewal of an unknown or expired lease returns it in `expired_lease_ids`.
10. **Replay.** The agent recomputes each replayed path's class. If the result's instructions equal the installed ones the path is kept (`kept_path_ids`); if different, a `PathUpdate` REPLACE is returned; if none exists, WITHDRAW with `REASON_NO_PATH`.
11. **Errors** follow the table in `common.proto`: `OUT_OF_POLICY` for a denied profile, destination or source address; `NO_PATH`; `CAPABILITY_INSUFFICIENT` with `required_sid_depth`; `INVALID_ARGUMENT` for a malformed request. The Endpoint API never returns topology: no vertex or edge IDs, and `debug` only if the server enables debug mode (off by default and not built in v0.1).
12. **Tenant comes from the identity**, never from the request. Profiles, destinations and source addresses are checked against the principal's policy on every request.

## Edge cases to cover

A destination that matches no advertised prefix (`NO_PATH`); a source address that matches none (`OUT_OF_POLICY` if not allowed, `NO_PATH` if allowed but unreachable); source equal to destination router (no SIDs needed: one uN would be wrong, so the path result has no instructions and the lease still applies); a topology change while a request is being computed (the result carries its topology sequence; a stale class is recomputed on next use); two sessions with the same class receiving one update each; a session that closes while an update is pushed; a slow endpoint that does not read its stream (bounded queue, then the session is closed with `UNAVAILABLE` rather than the agent blocking); a flood of requests (a per-session rate limit, `RESOURCE_EXHAUSTED`).

## Open questions for the maintainer

1. Is the `ConstraintProfile.exact` field (decision 1) the right way to ask for compliance exactness, or should it be a per-request field?
2. Do you agree that tier 3 and group requests answer `UNIMPLEMENTED` in v0.1 (decisions 2 and 4), and that no backup is returned (decision 3)?
3. Polling for the registry and profiles every 30 s (decision 6) means a new profile can take 30 s to reach agents. Acceptable for v0.1, or add a watch RPC to the operator API first?
