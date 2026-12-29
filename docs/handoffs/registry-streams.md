# Roadmap 20, package 3 handoff: streams, expiry and the capacity hold-down

`ddte-registry` now serves `WatchAvailable` and `WatchPreemptions`, expires reservations at their `end_time`, prunes old events, and preempts after a persistent capacity cut. The API did not change; the proto comments now state the contracts below.

## What changed

- `internal/registry/bandwidth`: `watch.go` (the emitter, the watchers and `WatchAvailable`), `events.go` (the event bus and `WatchPreemptions`), `sweep.go` (`Run`, `Sweep`), `options.go`. `Service.Run(ctx)` runs the emitter and the sweep; `ddte-registry` runs it beside the gRPC server. The streams work only while `Run` does, and end cleanly when its context ends.
- Migration 003: `links.oversubscribed_since` and an index on `reservation_events.created_at`.
- Settings: `--sweep-interval` (10s), `--event-retention` (24h), `--capacity-hold-down` (5m); environment `DDTE_REGISTRY_*` as the others.

## Contracts

- **Notify after commit only.** Every request that can change links runs through `Service.apply`, which tells the watchers and the event stream only after a successful commit. A rolled-back or retried attempt tells no one.
- **Absolute values.** After a commit the emitter re-reads each touched link's capacity and `AvailableByPriority` and sends those, never a delta. `touched` is the set of links the committing attempt locked, a superset of what changed; the emitter compares with the last state it sent and sends nothing for an unchanged link.
- **Versions.** One emitter assigns `version`, increasing within the process, in send order. The first message of every stream is a snapshot, which replaces the watcher's view whatever its version. Versions are never compared across a reconnect or a restart. A link with no reported capacity is omitted.
- **A slow watcher** has a bounded set of pending links (`WatcherMaxLinks`, 4096). Repeated changes to one link coalesce to the latest value first. A watcher with more distinct links waiting than the bound is closed with `RESOURCE_EXHAUSTED`, counted once, and reconnects for a snapshot. It never blocks the emitter or a commit.
- **Preemption events are handed over in memory after the commit, not read back from the table.** `bigserial` ids are assigned at insert, not at commit, so a reader resuming from the highest id seen could skip a lower id that commits later. The table is the durable record. An event lost between a commit and its delivery (a crash, or a subscriber dropped for falling behind, `EventBuffer` 1024) is not replayed.
- **Reconnect contract for `WatchPreemptions`** (package 7's client implements it): there is no resume cursor. After any (re)connect an agent calls `Confirm` for the reservations it holds and treats every one reported missing as released, sending its client a `PathUpdate`. Every subscriber gets every event created after it subscribed.
- **Expiry.** The sweep releases reservations with `end_time <= now` in batches (`BatchSize` 100), each in its own transaction with the links locked in key order as Release does, and writes a `REASON_LEASE_EXPIRED` event in the same transaction. One whose holder released it first is skipped without error. It also runs once at startup.
- **Capacity hold-down.** A capacity report that leaves a link holding more than its capacity stores the time in `oversubscribed_since` (the first such time is kept); a report at or above what is held clears it. The sweep also starts the timer if it finds a short link with none. When the shortfall has lasted `CapacityHoldDown`, the sweep preempts weakest hold first, newest first among equals, until the link fits, leaving each victim on all its links. Each is a `REASON_PREEMPTED` event with no preempting priority.
- **Retention.** The sweep deletes `reservation_events` older than the retention in batches.

## Things to know

- **`preempting_priority` is a plain `uint32`**, so an expiry or a hold-down preemption (zero) cannot be told from a preemption by a priority-0 reservation, except by the reason for an expiry. Logged in `docs/open-questions.md`.
- **Counters** (`Metrics.Snapshot`): watchers (gauge), watchers dropped, messages sent, events streamed, reservations expired, events pruned, and the hold-down's preemptions under the existing preemption counter. Names are provisional until the OpenTelemetry change under roadmap 13 (`docs/decisions.md`).
- **The sweep's tick is injectable** (`Options.Tick`); tests call `Sweep` directly with the injected clock. Auth is still dev mode until package 6.

## Tests

Unit tests: `PlanShedding`, watcher coalescing and dropping, the bounded event queue, the new settings. Integration tests (`go test -tags integration -race ./internal/registry/...`, with `DDTE_TEST_POSTGRES_DSN`): a snapshot then every change; a rolled-back transaction sends nothing; convergence under concurrent Reserve, Resize, Move and Release, with a watcher joining midway; a slow watcher dropped without delaying commits and given a fresh snapshot on reconnect; a preemption and an expiry on `WatchPreemptions`; expiry, batches, pruning and a sweep racing Release; shutdown with streams open, in the service and over gRPC; and the hold-down (a short dip, a persistent cut, recovery, a restart that keeps the timer).
