# Changelog

All notable changes to DSDN are recorded here. API changes are recorded in [api/CHANGELOG.md](api/CHANGELOG.md).

## Unreleased

### Added

- WP6b: the WAN TE agent's session layer in `internal/wante`: the `EndpointService` server (the `Session` stream, `RequestPath`, `RenewLeases`, `ReleaseLeases`, `PollUpdates`), bearer-token authentication through the IdentityService, per-request authorization, the lease table, the path-class cache, replay, and the SRH writer. All 22 TE scenarios pass through the API.
- The "golden" path requests are now called TE scenarios: the `golden/` directories became `scenarios/`, `golden-oracle.yml` became `scenario-oracle.yml` (job `scenario oracle (...)`), the tests were renamed to match, and `docs/te-scenarios.md` is the index. File contents are unchanged.
- Monorepo skeleton (WP0): the main Go module with a `replace` to `./api`, stub binaries in `cmd/`, the `internal/` and `pkg/` trees, the Makefile targets `tools`, `generate`, `build`, `test`, `lint` and `e2e`, `.golangci.yml`, and a test that enforces the license header on every source file.
- CI: pull-request checks, an e2e job that runs the lab preflight, and an XRd nightly gated on a self-hosted runner.
- `lab/preflight.sh`, which checks that a machine can forward uSID, and `lab/README.md`.
- WP1: a smoke test that imports every generated API package from the main module through the `replace`, a check that no external API package imports `dsdn.identity`, and a `go mod tidy` check in CI.
- WP2a: the srv6-labs-22 dataset as GoBMP JSON Lines files with a manifest, `internal/dataset` (conversion, manifest and model counts), and the `arango2gobmp` converter.
- WP2b: the replay collector `dsdn-replay`, which publishes the dataset to NATS JetStream on GoBMP's subjects with rate, loop, re-stamp and timed scenario events, and `internal/replay`.
- WP2c: the dataset generator (`lab/generator`, `lab/tools/gendataset`), which builds a GoBMP dataset from a containerlab topology or a synthetic ring or grid plus a params file, and the generated `srv6-labs-7-node` dataset.
- WP2d: the TE scenarios for srv6-labs-22 and for a generated parallel-link dataset (`srv6-labs-7-node-parallel`), the independent Python/networkx oracle and its CI job, the hand-derived carriers, and Go tests that check them against each other and the datasets. Brief rules 2 and 9 clarified.
- WP5: dev-mode identity and the operator API. `dsdn-platform` serves the internal IdentityService and the attribute registry and constraint-profile services behind one gRPC interceptor, with a static-token policy file, `OUT_OF_POLICY` denials, loopback binding and a startup warning. `pkg/constraints` builds the CEL environment from the registry and type-checks profiles. Adds `cel.dev/cel-go` (Apache-2.0).
- WP3a: the topology adapter interface (`internal/topology`) with the key formats, and the GoBMP adapter (`internal/topology/gobmp`): nodes merged across IS-IS levels, links held until both nodes exist, SRv6 SIDs, ASLA attributes, classified prefixes and advertisements, BGP nodes and peering links, with order-independent, idempotent output checked against the manifests and Jalapeno's graph.
- WP3 store: the Postgres graph store (`internal/topology/store`) with gapless sequences, a hash-deduplicated change log that is also the bus outbox, layer-filtered snapshots, retention, and operator attribute values (pending until their element exists); `Adapter.ApplyBatch` so a restart replay reports only the net change; an `integration (postgres)` CI job and `make test-integration`. Adds `jackc/pgx/v5` (MIT).
- WP3 service: `TopologyService` over gRPC (`GetSnapshot`, `WatchChanges`, operator-role only in dev mode), the JetStream consumer that ingests GoBMP in batches, the change-log publisher to NATS (`DSDN_TOPOLOGY`), operator attribute values stored through the topology service (including BGP nodes), and `dsdn-platform` wiring with `postgres-dsn` and `nats-url`. The `integration (postgres)` CI job now also starts NATS with JetStream.
- WP4a: `pkg/graph`: the in-memory IGP graph built from a snapshot plus changes, with derived per-algorithm topologies (Flex-Algo membership, affinity rules, metric types) and `Constrain`, cross-checked against the scenario oracle.
- WP4b: `pkg/solvers`: the shortest-path solver (all optimal paths ordered by rule 10, required waypoints, shortest-path DAG for the encoder), checked against the scenario oracle.
- WP4c: the CEL evaluator in `pkg/constraints` (freshness, fail-closed and fail-open, list attributes), the uSID encoder in `pkg/encoders`, and `pkg/compute`, which ties profile, solver and encoder together; the TE scenarios for both datasets pass at the library level. Adds `docs/cel-environment.md`.
- WP6a: the WAN TE agent proposal (`docs/proposals/wp6-wan-te-agent.md`), IGP prefixes and longest-prefix lookup in `pkg/graph`, and the source and destination resolver in `internal/wante`.
