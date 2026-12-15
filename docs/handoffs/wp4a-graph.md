# WP4 part a handoff: the graph

Branch `wp4a-graph`, first of three WP4 changes (graph, solvers, constraints and encoder with the scenario tests). No proto changed here; the list-attribute type that WP4c needs is PR #18.

## What was built

- `pkg/graph.Graph`: IGP routers and links, loaded from a snapshot (`Load`) and kept current with the topology service's changes (`Apply`: ordered, a change at or below the current sequence is skipped, a delete of something not held is not an error). Safe for concurrent use.
- `Graph.Topology(Selector{MT, Algorithm})`: derives the graph a router computes over. Algorithm 0 is every router and every link of the MT. A Flex-Algo is its member routers and the links its definition admits (include-any, include-all, exclude-any against the link's affinity), costed in the definition's metric. A link with no value in that metric (a missing delay) is not in the topology: absent, never zero.
- `Topology.Constrain(Constraints{KeepNode, Always, KeepLink, Cost})`: a narrower topology with the same router indexes. This is how a constraint profile will be applied in WP4c.
- `NodeLess`, `LinkLess`: the rule 10 ordering.

## How the acceptance criterion is met (so far)

The brief's WP4 row says "in-memory graph from snapshot plus changes". `TestLoadAndApply` covers the sequence handling. `TestDatasetTopologies` loads srv6-labs-22 through the real GoBMP adapter and checks, against the manifest and the independent Python oracle: router and link counts for algorithm 0, the router count in each Flex-Algo, and that every hop of every TE scenario is an edge of the topology its request is computed in, with the oracle's cost. That cross-check found a bug of mine: I had the Flex-Algo metric types as 1, 2, 3 where RFC 9350 says 0, 1, 2.

Mutation checks, all caught: exclude-any ignored, include-any ignored, absent delay treated as zero, definition priority ignored, tie to the lower router ID, an ASLA for another application used, extended admin group not preferred, membership not required, MT ignored, request endpoints droppable, stale changes applied.

## Decisions the brief did not specify

In `docs/open-questions.md` (WP4 rows): which Flex-Algo definition wins, how affinity is read, what the graph holds, tie ordering, the list attribute (PR #18) and where the encoder's exact flag comes from (WP6).

## Not done

- Solvers, CEL evaluation, the encoder, TE scenario tests, `docs/cel-environment.md`: the next two changes.
- k-shortest paths and disjoint pairs (in the HLD, not in the brief's WP4 row): deferred to when a solver needs them.

## CI results

All passed on PR #19: `lint, test, build`, `integration (postgres)`, `e2e (preflight)` and `changes`; `api (buf, generated code)` was skipped (no api paths changed).
