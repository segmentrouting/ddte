# WP6 part c handoff: platform clients, change push and the binary

Two stacked pull requests: **6c-1** (#29, branch `wp6c1-platform-clients`) and **6c-2** (branch `wp6c2-change-push`, stacked on 6c-1; retarget to `main` once #29 merges). No proto changed in 6c; the two api additions it needed (`REASON_INVALID_REQUEST`, `REASON_RESOURCE_EXHAUSTED`, `InstalledPath.bandwidth_bps`) merged first as #28. This is the last WP6 part. WP7 waits for your review.

## What was built

**6c-1: the agent as a binary**

- `Feed`: a snapshot of the platform's topology, then `WatchChanges` from the snapshot's sequence plus one. A new snapshot is taken only on `OUT_OF_RANGE`; other errors resume. An inconsistent snapshot is never loaded. `graph.ApplyDelta` reports what a batch did (added, modified, removed, prefixes changed).
- `RegistrySync`: reads the attribute registry and constraint profiles every 30 s and applies them only when they changed.
- Readiness: every call answers `UNAVAILABLE` until the agent holds a topology and a registry.
- `AgentConfig` (flags, then `DSDN_WAN_TE_*`, then a file), `LoadServices`, `Run`, and `cmd/dsdn-wan-te`. Dev mode only: plaintext, loopback unless overridden, a startup warning. The platform token comes from the environment only and is never logged. `internal/runner` and `config.IsLoopback` are shared with the platform.
- The new reasons are wired in; a Replay echoes `InstalledPath.bandwidth_bps`.

**6c-2: change push and the path-class index**

- `basis.go`: what a computed path depends on (see the decision below).
- `classes.go`: the class cache is now kept across changes that do not touch an entry, instead of being dropped on every sequence change.
- `push.go`: `Changed(delta)` and `Reloaded(seq)` recheck the affected leases of live sessions and push a `PathUpdate` to the owning session only. Pushes are serialized, deduplicated, and retried on a transient failure.
- `integration_test.go`: the real-services test.

## How the acceptance criteria are met

| Criterion | Where |
| --- | --- |
| A link removed in a replay scenario pushes replacements to affected sessions only | `TestALinkRemovedPushesToTheAffectedSessionOnly` (unit, in-memory) and the last subtest of `TestAgentAgainstThePlatform` (the collector withdraws the xrd03-xrd04 link on NATS; the platform ingests it; the agent pushes to the session that depends on it and not to the other) |
| A restart test | `TestRestartedAgentKeepsWhatIsStillRight`: a new agent over the same graph has no leases or sessions; a poll for an old path ID answers `LEASE_EXPIRED`, and the endpoint's Replay reattaches the path under its own IDs, which can then be renewed. The platform's own restart is covered in WP3 |
| Every TE scenario through the API against the platform and replay collector in CI | `TestAgentAgainstThePlatform`: all 22 requests (15 srv6-labs-22, 7 srv6-labs-7-node-parallel), in the existing `integration (postgres)` job (Postgres and NATS). The operator attribute values and the constraint profiles are loaded through the platform's operator API |
| Change index: only affected paths | `TestCacheAdvance`, `TestAffectedSelection`, `TestBasisCoversWhatTheAnswerDependsOn`, `TestTheCacheSurvivesChangesThatDoNotTouchIt` |

Other tests: a replacement is pushed once and a newer one supersedes it; an unchanged outcome is not pushed twice; a transient failure is retried; a closed session is not pushed to; a snapshot reload rechecks every path; a broad path (egress failed for capability) is rechecked on any removal.

## A bug the integration test found

The feed asked for the IGP layers. The platform puts prefixes only in the composite layers, so against a real platform no destination ever resolved (`no advertised prefix covers the destination`). The in-memory tests loaded prefixes straight into the graph and could not see it. The feed now follows the composite layers (`feedLayers`), which hold the IGP elements too.

## Decisions the brief and proposal did not specify

All in `docs/open-questions.md`. The ones that need your view:

1. **What a path depends on (the basis).** The routers and links of the best path and its alternatives, plus every link on a native shortest path between any two routers of the best path. The last part exists because removing an equal-cost branch that the constraints had excluded can turn a uA into a uN. A path over 16 routers, or one chosen while another egress failed on capability, depends on everything. This errs toward pushing too often, never too rarely.
2. **Added or changed elements recheck every path**, because they can make any path better. Only removals are selective.
3. **A prefix change rechecks every path.** Cheap, and prefixes can change which router is cheapest.
4. **Pushes go only to live sessions.** Unary and detached leases use `PollUpdates` or Replay.
5. **A path is pushed only if the outcome differs from the last push**, and an issued replacement is not rechecked until the endpoint renews the new lease.
6. **Composite layers for the feed** (above).
7. The platform token and the `UNAVAILABLE`-before-ready behavior (6c-1).

## Checks I ran that CI does not

- 21 mutations of the change-push and index logic. All are caught except one equal one: removing the equal-cost alternatives from the basis changes nothing on these datasets, because the native shortest-path edges already cover them. I left the code as defense in depth.
- `go test -race` on `internal/wante`, and the integration test three times in a row against local Postgres and NATS.

## Limits

- The integration test checks that the unaffected session gets no push right after the affected one does; a late wrong push would not be seen. The in-memory test checks it exactly.
- Dev mode only. mTLS and workload identity are not built. NATS has no authentication in CI (a throwaway server).
- `want_backup`, `want_factored`, group requests and binding SIDs are still not built; tier-3 paths are `UNIMPLEMENTED`. `bandwidth_bps` reserves nothing.

## CI results

All passed on #29 (6c-1) and #30 (6c-2): `lint, test, build`, `integration (postgres)` (which now runs the agent against the platform), `e2e (preflight)` and `changes`; `api (buf, generated code)` was skipped (no api paths changed).
