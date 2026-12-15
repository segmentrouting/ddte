# WP6 part b handoff: the agent's session layer

Branch `wp6b-session`. Second of three WP6 changes; the design is `docs/proposals/wp6-wan-te-agent.md`. No proto changed. Part c (platform clients, change push, `dsdn-wan-te` main, CI against the platform) is next and waits for your review.

## What was built

In `internal/wante`:

- **`Service`**: the `EndpointService` server. It is built from a graph, an IdentityService client, the static service map and a `Config`. `SetRegistry` takes the attribute definitions and constraint profiles (6c feeds it from the operator API every 30 s); profiles that do not compile are left out and reported. `Run` sweeps expired and abandoned leases; `Sweep` does one pass.
- **`Session` stream**: Hello (validated, source addresses authorized, never checked against the peer), Welcome, an optional Replay straight after Hello, path requests, group requests (answered `REASON_UNIMPLEMENTED`, stream stays open), Renew, Release. Responses go through a bounded queue and a sender goroutine; a session that does not read is closed with `UNAVAILABLE`. Each session has a token-bucket rate limit; a flooding session is closed with `RESOURCE_EXHAUSTED`.
- **Unary forms**: `RequestPath`, `RenewLeases`, `ReleaseLeases`, `PollUpdates`, with a per-principal rate limit.
- **`Authenticator`**: the gRPC interceptor. It reads the bearer token, has the IdentityService resolve it once per stream or call, and puts the principal in the context. Tenant and tier come from there and nowhere else. An unreachable identity service is `UNAVAILABLE`, not `UNAUTHENTICATED`; neither the token nor the service's error text is logged or returned.
- **Path requests** (`paths.go`): tier-3 principals get `UNIMPLEMENTED`; the destination is resolved with the 6a `Resolver`; policy is asked before the profile or any topology fact is revealed (a destination nobody advertises is `NO_PATH` only if policy allows the prefix as written, otherwise `OUT_OF_POLICY`); then the source router, the path classes and the encoded instruction. Exactness comes from the profile's `exact` (compliance) or the request's `bandwidth_bps` (reservation). Anycast takes the cheapest egress, ties to the lower router key. The result has the instruction (outer destination, carriers, an RFC 8754 SRH when there is more than one carrier), metrics summed from the links (an absent metric stays absent), the lease, the resolved prefix, the profile and the source echoed, `DIVERSITY_NONE`, and no backup, factored form or debug data.
- **Path classes** (`classes.go`): keyed by first-hop router, egress router, profile, exactness and the capabilities that change the computation (SID depth, modes, format). An entry serves only while the graph sequence is unchanged and it is younger than `ClassMaxAge` (freshness can expire without a topology change). Failures are cached too. A new registry starts with an empty cache. This is deliberately coarse; the link and router index that keeps entries across unrelated changes is 6c.
- **Leases** (`leases.go`): 60 s, renew interval 20 s, stale-session cleanup 120 s, all configurable. A lease holds what is needed to recompute its path. A dropped session's leases are kept for the stale timeout; Replay reattaches them. A principal holds at most `MaxLeasesPerPrincipal` (10 000). One principal can never renew, release or take over another's lease.
- **Replay and PollUpdates** (`service.go`): every listed path is recomputed and re-authorized. Unchanged: kept (Replay) or no update (poll). Changed: REPLACE under a new path ID and lease, issued once even if polled again before the endpoint switches. No route, policy denial or a removed profile: WITHDRAW with the reason. A path the agent does not know, or whose lease lapsed: WITHDRAW `REASON_LEASE_EXPIRED`. If the identity service cannot be asked, the call fails with `UNAVAILABLE` and no path is withdrawn.
- `internal/datasettest` now owns the TE scenario loading (request types, profile builder, operator attribute loader); `pkg/compute`'s test uses it instead of its own copy.

## How the acceptance criteria are met

Brief, WP6: "Endpoint API session: capabilities, replay, request, lease, renew, release; path-class cache; a topology change pushes replacement paths to affected sessions only; TE scenario tests pass through the API."

| Criterion | Where |
| --- | --- |
| Session: capabilities, replay, request, lease, renew, release | `TestSessionProtocol`, `TestPathRequests`, `TestLeases`, `TestReplay`, `TestSessionLeasesSurviveABriefDisconnect`, all over real gRPC connections (in-memory) with the real IdentityService |
| Path-class cache | `TestClassCache`: same router, egress and profile share an entry; a different capability does not; a moved graph, an old entry or a new registry do not serve it |
| TE scenario tests pass through the API | `TestScenariosThroughAPI`: all 15 srv6-labs-22 and all 7 srv6-labs-7-node-parallel requests pass, as a session request and as a unary one (44 subtests), including g11 (profile `exact`) and the reservation cases (`bandwidth_bps`). The proposal expected g11 to wait for 6c |
| A topology change pushes replacement paths to affected sessions only | **Not in this part.** What exists: recomputation and replacement (`PollUpdates`, `TestPollUpdates`, and Replay). The push and the link/router index are 6c |

Also tested: authentication failures and an identity service that is down or returns no principal, malformed input at every boundary, policy denials that do not leak topology, anycast cost and tie, the rate limits, the slow-consumer bound, lease quota and expiry, cross-principal replay, and a replay with the identity service down. `internal/wante` coverage is 90%.

Mutation checks, 25 mutations of the security and lease logic (authorization skipped or inverted, fail-open on identity errors, principal checks removed, expiry boundaries, class cache validity, cheapest and tie selection, exactness, SRH segments left, tier 3, queue bound, replay reattachment, undeclared source accepted, replacement reuse, empty principal, replay bound, TE metric, rate limit, Replay ordering). Five survived at first; two were real test gaps (anycast cost and tie, empty principal ID) and now have tests; the other three were in a check I had typed wrongly and are caught. All 25 are caught.

## Decisions the brief and proposal did not specify

All in `docs/open-questions.md` (eight new rows). The ones that need your view:

1. **The `Reason` enum has no value for a malformed request or an exhausted quota.** I report them as gRPC statuses on the unary forms and as an `ErrorDetail` with an unspecified reason on the stream. I suggest a small api PR adding `REASON_INVALID_REQUEST` and `REASON_RESOURCE_EXHAUSTED`.
2. **`InstalledPath` lacks the bandwidth** the path was computed with, so a replayed reservation path is replaced by a natural-routing one. I suggest adding `optional uint64 bandwidth_bps` to it.
3. A request with both `bandwidth_bps` and a profile `exact`: compliance wins.
4. Encapsulation: the endpoint's first reduced flavor, else its first flavor, else H.Encaps.Red; reduced puts the first carrier in the outer destination and lists the rest in the SRH. The SRH's Next Header is by destination family and flavor.

## Open questions for you

1. Do you want the two api additions above (`Reason` values; `InstalledPath.bandwidth_bps`) as separate PRs before 6c, or later?
2. Is "compliance wins over reservation" right?
3. A tier-3 principal may open a session but gets `UNIMPLEMENTED` for paths. Would you rather refuse the session?

## Not in this part

`want_backup` and `want_factored` are accepted and ignored. `bandwidth_bps` selects the encoding and reserves nothing; `observed_bps` is ignored. `drain` on release is accepted and has no effect: the agent holds no forwarding state. `since_topology_sequence` on a poll is not used as an optimization, because policy, profiles and attribute freshness can change without the topology moving. Debug mode is not built.

## CI results

All passed on PR #27: `lint, test, build`, `integration (postgres)`, `e2e (preflight)` and `changes`; `api (buf, generated code)` was skipped (no api paths changed).
