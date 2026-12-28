# WP3 part 3 handoff: the topology service

Branch `wp3c-service`, last of three WP3 changes (adapter, store, service). No proto changed. (In the brief, "WP3b" is the gNMI adapter; it still waits for the gnmic capture.)

## What was built

- `internal/topology/service`: `TopologyService`.
  - `GetSnapshot`: chunked, filtered by layer, every chunk carries the same sequence, the last has `last = true`.
  - `WatchChanges`: `from_sequence` inclusive. It sends the backlog in pages without waiting, then blocks until a write wakes it (a notifier, with a poll as a backstop). It takes the wake channel before reading, so a write between the read and the wait is not missed. A layer-filtered stream advances past sequences it skipped, so it never repeats work.
  - Errors: `OUT_OF_RANGE` (too old or beyond latest), `INVALID_ARGUMENT` (bad layer), `INTERNAL` with no cause in the message.
  - `Publisher`: reads unpublished changes from the log (the outbox), publishes them in order to JetStream with `Nats-Msg-Id` = sequence, then marks them published. After a crash it resumes where it stopped.
  - `RunRetention`: prunes the log on a window; never removes what has not been published.
- `internal/topology/ingest`: the JetStream consumer. An ordered consumer reads the GoBMP stream from the first message. The replay of what is already there is applied as ONE batch (`Adapter.Begin`/`End`), so a restart writes nothing when the store already has the state. After that, live messages are applied in batches. A rejected message is logged and skipped; a store failure is fatal and the process exits.
- `Adapter.Begin`/`End` (GoBMP implementation): a batch too large for one slice. `ApplyBatch` is now built from them.
- Store: BGP nodes take operator attributes (PR #16 added the field); `Changes` also returns the next sequence to ask for.
- Operator API: `SetAttributeValues` now goes through a `ValueSink`, so with Postgres on it stores values in the topology store, and reports real `applied` and `pending` counts. Without Postgres it behaves as before (in memory, all pending). A duplicate assignment in one batch counts once; the last wins.
- `dsdn-platform`: `postgres-dsn` turns on the topology service, `nats-url` adds ingest and publishing. The topology API is operator-role only in dev mode.
- `internal/natsconn`: connection settings shared by the platform and the replay collector (TLS needed off loopback).
- CI: the `integration (postgres)` job also starts `nats:2.11 -js` and sets `DSDN_TEST_NATS_URL`. `make test-integration` documents both.

## How each acceptance criterion is met

| Criterion | Evidence |
| --- | --- |
| Consumes GoBMP messages from GoBMP or the replay collector | `TestTopologyEndToEnd`: the replay collector publishes srv6-labs-22 to a real NATS JetStream; the platform ingests it into a real Postgres |
| Graph store matches the manifest | the same test, over gRPC: nodes, BGP nodes and links per MT equal the manifest |
| Replaying twice changes nothing | store test from the previous change; the restart subtest below |
| Serves snapshots and a sequenced change stream | `GetSnapshot`, `WatchChanges` in the end-to-end test (a published `del` arrives with a sequence after the snapshot's); unit tests for paging, filtering, `OUT_OF_RANGE` and cancellation; the `DSDN_TOPOLOGY` stream holds every sequence once, in order |
| A restart rebuilds the same state | the end-to-end test stops the platform and starts a new one on the same database and feed: same sequence, same element count |
| Operator values | `SetAttributeValues` through the real API: one existing node applied, one missing key pending; the value shows in the snapshot |
| No topology for endpoints | an endpoint token gets `OUT_OF_POLICY` on `GetSnapshot` |

Mutation checks I ran, each caught: no paging when the batch is full, next sequence taken from the last returned change (repeats on filtered streams), `OUT_OF_RANGE` removed for too-old, marking the wrong sequence as published, catch-up writing per fetch instead of once, a store failure swallowed.

One I could not turn into a deterministic test: taking the wake channel after the read instead of before. The window is a few microseconds. The `Notifier` test shows the contract the service relies on.

## Things to know

- Deleting a router also deletes its links, prefixes and peering, so one withdrawn `ls_node` produced 16 changes in the end-to-end run (365 to 381). My first assertion expected one; it was wrong, not the service.
- The end-to-end test waits for asynchronous ingest with a polling loop and a 60 second guard (the only place in the suite that sleeps). It deletes and recreates the `goBMP` and `DSDN_TOPOLOGY` streams, so it must only point at a throwaway NATS.
- `make test` still needs no network; everything that needs Postgres or NATS is behind the `integration` tag.

## Decisions the brief did not specify

In `docs/open-questions.md` (WP3 service rows). The ones that need you:

1. **Topology API access.** Operator-role tokens only. Agents will need `WatchChanges` in WP6/WP7, so this will change then (a separate role, or a different service).
2. **Change-stream names** (`DSDN_TOPOLOGY`, `dsdn.topology.changes`, 24h) are my choice.
3. **The GoBMP stream must keep the defining messages**, since every start replays from the first one. Real GoBMP deployments with message expiry would need a different recovery (a stored adapter state). A stored element that the replay no longer produces is not removed.
4. **A store failure kills the process**; a supervisor restarts it.

## Not done, on purpose

- gNMI adapter (waits for the capture). BGP unicast and VPN prefixes (3a2). Apache AGE writes (deferred by you). A reconcile step for stored elements the feed no longer holds. Production NATS authentication beyond TLS/mTLS.

## CI results

All passed on PR #17: `lint, test, build`, `integration (postgres)` (now with NATS: the end-to-end test ran against real Postgres and NATS containers), `api (buf, generated code)` (runs because the Makefile and `ci.yml` changed), `e2e (preflight)` and `changes`.
