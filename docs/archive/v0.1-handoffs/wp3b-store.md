# WP3 part 2 handoff: the graph store

Branch `wp3b-store`, second of three stacked WP3 changes. (In the brief, "WP3b" is the gNMI adapter. This is the store, the second part of WP3, so docs call it "WP3 store".) No proto changed.

## What was built

- `internal/topology/store`: the Postgres store.
  - Current state in `topology_elements`, the merged element (collector fields plus operator attributes) with a SHA-256 of its deterministic encoding.
  - An append-only change log, `topology_changes`, that is also the outbox for the bus.
  - **Gapless sequences**: one counter row, locked and incremented in the transaction that makes the change. A failed batch rolls back and leaves no gap.
  - `Apply`: an upsert whose merged content hashes the same as the stored element is a no-op (no write, no sequence). A delete of a stored element writes a tombstone (carrying the removed element) and advances the sequence; deleting something not stored does nothing.
  - `Snapshot`: streamed in chunks, filtered by layer, consistent with one sequence (a repeatable-read read-only transaction).
  - `Changes(first, layers, limit)`: `first` is inclusive. `ErrTooOld` if retention has removed it, `ErrAhead` if it is beyond the store.
  - Outbox: `Unpublished`, `MarkPublished` (never moves back, refuses an unassigned sequence). `Prune(cutoff)` removes old entries but never one the publisher has not confirmed.
  - `SetValues`: operator attribute values live in their own table keyed by element key. A value for an element that does not exist is held and counted as **pending**; when the element arrives, `Apply` merges it. A value on an existing element is **applied** and produces an ordinary upsert (source `operator`). A collector re-advertisement never clears values, and setting a value never touches collector fields.
  - Embedded SQL migrations with a `schema_migrations` table; the store refuses a database migrated by newer software. An optional schema name keeps tables apart and isolates tests.
- `Adapter.ApplyBatch` (and its GoBMP implementation): apply many messages as one unit and return only the net change. See "Finding" below.
- CI: an `integration (postgres)` job that runs `make test-integration` against an `apache/age:release_PG18_1.7.0` service container (trust authentication, no password, reachable only from the runner). `make test` stays free of network and services; the database tests are behind the `integration` build tag, and the linter now covers tagged files.
- New dependency: `github.com/jackc/pgx/v5` (MIT; transitive `puddle` MIT, `pgpassfile` and `pgservicefile` MIT, `kr/text` MIT, `go-internal` BSD-3).

## Finding that changed the design

My first version of the restart test replayed the dataset into an empty adapter message by message, and the sequence moved from 423 to 503. Cause: an empty adapter passes through states that never existed (a node before its SIDs arrive, a link before its nodes), and each was written. The end state was right, but a real consumer would have seen 80 spurious changes, including elements that briefly lack data. Fix: `ApplyBatch` returns only the net change, so a restart replay is a batch, every element hashes equal to what the store holds, and nothing is written or published. The service (next change) must consume the feed in batches.

## How each acceptance criterion is met

| Criterion | Evidence |
| --- | --- |
| Graph store matches the manifest | `TestMatchesManifestReplaysAndRestarts`: nodes, BGP nodes and links per MT read back from the store equal the manifest; the store's snapshot equals the adapter's state |
| Replaying twice changes nothing | the same test: a second replay leaves the sequence where it was |
| A restart rebuilds the same state | the same test: a new store handle and an empty adapter replaying the feed give the same sequence and the same snapshot; the change log has every sequence once, in order |
| Sequenced change stream | `TestChangesAreInclusiveFilteredAndBounded`, the gapless and rollback tests, and `TestSequencesAreGaplessUnderConcurrentWriters` (two writers, 50 changes, sequences exactly 1 to 50) |
| Snapshots | `TestSnapshotFiltersByLayerAndChunks` |

Serving them over gRPC, publishing to NATS and wiring into `dsdn-platform` are the next change.

Mutation checks I ran, each caught: hash no-op removed, operator values not merged on upsert, prune ignoring the publisher, exclusive instead of inclusive `first`, retention check removed, counter row not locked, values deleted with their element. (One of my own mutations did not compile and so proved nothing; I redid it.)

## Decisions the brief did not specify

In `docs/open-questions.md` (WP3 store rows). The ones that need you:

1. **The proto contradicts itself on `WatchChanges`.** `GetSnapshot` says "apply WatchChanges from the snapshot's sequence + 1", but `WatchChanges` says it "streams changes after `from_sequence`". Taken together a consumer at snapshot N asking from N+1 would lose change N+1. The store treats `first` as inclusive. Proposed: a comment-only api PR saying `from_sequence` is the first sequence wanted, inclusive.
2. **Operator attributes on BGP nodes and prefixes.** `ElementKind` has `BGP_NODE` (and `PREFIX`, which WP5 refuses), but `BgpNode` and `Prefix` have no `attributes` map. A value set on a BGP node can only stay pending. Options: add `attributes` to `BgpNode` (and `Prefix`) in an api PR, or remove those kinds from `ElementKind`.
3. Smaller: the element hash is stable for one build of the generated code and may differ after an upgrade, which costs one redundant change, never a wrong one; retention is a function (`Prune(cutoff)`), and the window itself is configuration in the service; a key that names two attributable elements is applied to each; after a restart nothing removes a stored element that the replay no longer produces (only matters if messages were lost), which the service handles by comparing the replay with the store.

## CI results

All passed on PR #15: `lint, test, build`, `integration (postgres)` (the new job: every store test against `apache/age:release_PG18_1.7.0`), `api (buf, generated code)` (it runs because the Makefile changed), `e2e (preflight)` and `changes`.
