# WP4 part b handoff: the solvers

Branch `wp4b-solvers`, second of three WP4 changes, stacked on `wp4a-graph` (PR #19). No proto changed.

## What was built

- `pkg/solvers.Solver` interface and `SPF`: Dijkstra over a `graph.Topology`. `Solve` returns **every** optimal simple path (up to a limit, default 256) ordered by rule 10, so the first is the one all implementations choose and the rest are the equal-cost alternatives. Parallel links are separate paths. With `Via`, it returns the cheapest simple paths through the routers in order.
- A constrained shortest path is the same solver on `Topology.Constrain(...)`. There is one implementation and the solver knows nothing about profiles.
- `Distances`, and `ShortestDAG(src, dst)`: the links that lie on some shortest path between two routers (an edge qualifies when the way to its tail, its cost and the way on from its head add up to the shortest cost). It answers what the encoder needs without enumerating paths: whether the shortest path is unique (`Unique`), and whether every equal-cost path survives a constraint (`Has`).
- Costs are `uint64` and sums are checked, so a huge cost from a profile's cost expression makes a router unreachable instead of wrapping to a cheap one. A zero-cost cycle cannot loop the path walk.
- `internal/datasettest`: loads a committed dataset through the GoBMP adapter into a graph, for the library's tests.

## How the acceptance criterion is met (so far)

"SPF and constrained SPF per Flex-Algo; TE scenario tests pass at the library level." `TestScenarioPaths` solves the 13 TE scenarios of srv6-labs-22 that need no operator attribute (algorithm 0 and the three Flex-Algos, delay optimisation, include and avoid, both no-path cases) and compares with the Python oracle: the same set of optimal paths in the same order (so the same first path), the same cost, and for every pair of positions on the chosen path the same shortest cost, the same number of shortest paths and the same "all shortest paths still valid" answer. The three requests with an operator-attribute filter (g09, g11 and the list type) come with the constraint engine in the next change.

Mutation checks, all caught: no rule 10 sort, link order lexical instead of numeric, via paths not simple, cheapest not kept, DAG not requiring tightness, zero-cost cycle walk, reverse search swapped, uniqueness check weakened, overflow guard removed. One mutation survived and is equivalent: the early stop in the path walk is also enforced when legs are combined, so behaviour is the same and only the work bound differs.

## Decisions the brief did not specify

- The solver returns all optimal paths rather than one, because the encoder and the scenario set need the ECMP facts. The cost is bounded by the limit.
- k-shortest paths and disjoint pairs (HLD solver list, not the brief's WP4 row) are not built; nothing in the scenario set needs them. They would be new `Solver` implementations.

## CI results

All passed on PR #20: `lint, test, build`, `integration (postgres)`, `e2e (preflight)` and `changes`; `api (buf, generated code)` was skipped (no api paths changed).
