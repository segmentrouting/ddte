# Roadmap 20, package 2 handoff: the registry's bandwidth core

`ddte-registry` now serves `BandwidthService`'s Reserve, Resize, Move, Release and Confirm. WatchAvailable and WatchPreemptions answer `UNIMPLEMENTED` until package 3.

## What changed

- `internal/registry/bandwidth`: the logic (`Available`, `PlanAdmission`, owner canonicalization, validation) is plain Go with unit tests; `Service` runs it over `internal/registry/store`.
- Migration 002 adds `reservation_events`: one row per preemption (owner, the preempting setup priority, the victim's links, reason, calling agent, time), written in the transaction that preempts. Package 3 streams from it.
- `internal/registry/server.go` registers the service.

## How it behaves

- **Available at a setup priority** is the capacity minus what reservations with a hold priority at least as strong hold (`Available`, one function; package 3's `WatchAvailable` reuses it). A larger hold number is weaker; equal priority is never preempted.
- **Capacity** is the latest value an agent reported, applied in the request's transaction. A link never reported refuses, which is neither zero nor unlimited. A refusal still commits the reports.
- **All or none.** A request locks every link it touches in key order. Victims are chosen per link, weakest hold first, then newest, and are preempted only if every link then fits. A victim is released on all its links. A refusal lists every link that lacks capacity, with what is available there. For Resize and Move, "available" is the most the reservation could hold in total on that link, since its own amount is replaced.
- **Preempting reservations on links the request has not locked** widens the lock set and retries (at most 8 times, then `ABORTED`). Deadlocks and serialization failures retry the same way.
- **Resize** down always succeeds. Up is admitted like Reserve at the reservation's setup priority. It must name exactly the reservation's links.
- **Move** admits the new links at the setup priority, counting shared links once, then swaps. A refused Move leaves the old reservation as it was.
- **Owners** are canonical: IPv6 in one spelling, a null endpoint as `0.0.0.0` or `::`, a path class by its ID. A second Reserve for a held owner is `ALREADY_EXISTS`.
- **Times.** `start_time` is `UNIMPLEMENTED`. `end_time` must be after now; it is stored and nothing expires it until package 3.
- **Bounds** are constants in `limits.go`: 512 links a request, 1024 bytes a link key, amounts 1 to 2^50 bps, 10,000 owners in a Confirm.

## Things to know

- **The proto has no field for preempted owners in a response**, so they are in `reservation_events` and in the log only. No API change was made.
- **The caller's identity is dev-mode**: the `x-ddte-agent` metadata value, trusted as stated, `dev` if absent. Nothing is authenticated until package 6.
- **Metrics are plain counters** (`Service.Metrics().Snapshot()`), not exported, with provisional names. See the open question in `docs/open-questions.md`.
- **Capacity below what is held** is flagged, not corrected: new and larger reservations on the link are refused and nothing is preempted. The design (`docs/design/registry.md`, link capacity) now says the registry preempts after the lower capacity has been reported continuously for a configurable hold-down (5 minutes by default), weakest first and newest first among equals, with notice to the holders. That is not built; it belongs in package 3 with the expiry sweep.
- Capacity reports and amounts above 2^50 are refused; a reported capacity of 0 is allowed and means nothing can be reserved.

## Tests

Unit tests cover every boundary of `Available`, the all-or-none planner, owner spellings and validation. Integration tests (`go test -tags integration -race ./internal/registry/...`, with `DDTE_TEST_POSTGRES_DSN`) cover each method, preemption order and the event log, refused Move, oversubscription, times, and a concurrency test in which 16 workers contend for four links while checkers read the sums: no link ever holds more than its capacity.
