# WP4 part c handoff: constraints, the uSID encoder and the scenario tests

Branch `wp4c-encoder`, last of three WP4 changes. It builds on the list-attribute api change (PR #18) and the solvers (PR #21 lands them on `main`; they merged into the stacked branch with #20, so I opened #21 to carry them). No proto changed here.

## What was built

- `pkg/constraints`: the CEL **evaluator**. `Env.Compile` prepares a profile; `Compiled.Constraints` returns `graph.Constraints` (node filter, link filter, cost) and a `Stats` of exclusions. Freshness is judged at evaluation time with an injected clock. `ATTRIBUTE_TYPE_STRING_LIST` is supported in the environment (`list<string>`), and `internal/operator` validates list values (at most 256 items, each at most 1,024 bytes). Missing and stale data rules are in `docs/cel-environment.md`, the delivery the brief assigns to WP4.
- `pkg/encoders.EncodeUSID`: the SRv6 uSID encoder, implementing rules 1 to 8 and 10. A uN segment is safe only if the path is a shortest path between its ends in the algorithm's own topology and every equal-cost shortest path also survives the request's constraints; when the path must be exact it must also be the only shortest path and cross no parallel links. A uA is used for a single hop no uN can express; protected by default, unprotected for compliance. It finds the fewest SIDs, packs them into F3216 carriers (a uN's node field, a uA's function field), chunks more than six into further carriers that go in an SRH, and returns a `CapabilityError` (never a truncation) when the headend's modes, format or SRH depth do not allow the encoding.
- `pkg/compute`: ties it together. `Engine.Prepare` compiles a profile once; `Engine.Compute` selects the algorithm's topology, applies the constraints, solves (with waypoints) and encodes. Errors are `ErrNoPath`, `*encoders.CapabilityError` and `ErrInvalid`. This is what the WAN TE agent (WP6) calls.

## How the acceptance criteria are met

"Attribute registry and CEL constraint profiles; SPF and constrained SPF per Flex-Algo; uSID encoder (uN and uA, F3216 packing, MSD-aware); TE scenario tests pass at the library level."

| Criterion | Evidence |
| --- | --- |
| TE scenario tests pass at the library level | `pkg/compute.TestScenarios`: all 15 requests of srv6-labs-22 and all 7 of srv6-labs-7-node-parallel go through profile, engine, solver and encoder. The path equals the oracle's chosen path (nodes and link IDs), the carrier equals the hand-derived carrier (address, each SID's kind, router, link, protected flag), and the three error cases (`NO_PATH` twice, `CAPABILITY_INSUFFICIENT`) are returned |
| CEL constraint profiles | `pkg/constraints/engine_test.go`: filters, fail-closed and fail-open, expiry, absent measurements, cost conversion, evaluation errors, and a test that compiles every example in `docs/cel-environment.md` |
| uSID encoder, uN and uA, F3216, MSD-aware | `pkg/encoders/usid_test.go`: natural path is one uN, forced links need a uA per hop, protected and unprotected, more than six SIDs need an SRH and are refused without one, declared modes, other formats, missing SIDs, exact paths without parallel links, tie ordering |
| Per Flex-Algo SPF and constrained SPF | the previous two changes, and every Flex-Algo request in `TestScenarios` |

Mutation checks, 25 of them, all caught except two equivalent ones that I removed from the code: closed-versus-open handling, staleness off, inclusive expiry, ttl with no collection time, absent built-in read as zero, negative and infinite costs, rounding, list values dropped, DAG in the wrong topology, constraints ignored in uN safety, exact ignoring uniqueness (needed a diamond test), exact ignoring parallel links, protected flag inverted, uN function slot, SRH check removed, carrier size, tie-break, list limits. The two equivalent ones were a redundant condition for offering a uA and an unreachable kind comparison in the tie-break.

## Decisions the brief did not specify

In `docs/open-questions.md` (WP4 rows). The ones that need you:

1. **Freshness policy is now enforced the way I read the HLD**: a fail-closed attribute excludes an element that lacks it even if the expression guards with `has()`; a fail-open attribute honours `has()`. WP5's warning text already implied the second half; the first half is my addition.
2. **No cost expression with a Flex-Algo** (refused), matching the oracle.
3. **SRH depth = carriers - 1**: my reading of `Capabilities.max_sid_depth`.
4. **A uA-only headend gets a hop-by-hop encoding**, a headend that declares no modes is treated as supporting both.
5. **Exactness is still an input** to the encoder (your answer); its source is a WP6 decision.

## Not done

- k-shortest paths and disjoint pairs (HLD, not brief). The factored form and service SIDs (rule 9), which belong with the API in WP6. The scenario set has no case for rules 7 and 9 and none for more than six SIDs; the encoder's SRH logic is tested only on a synthetic chain.
- Attribute metrics beyond the two counters in `constraints.Stats`: OpenTelemetry wiring comes with the agent.

## CI results

All passed on PR #22: `lint, test, build`, `integration (postgres)`, `e2e (preflight)` and `changes`; `api (buf, generated code)` was skipped (no api paths changed).
