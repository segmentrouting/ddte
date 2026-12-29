# Roadmap 20, package 4 handoff: the group registry

`ddte-registry` now serves `GroupService` (Designate, Renew, GetDesignation) and `RegistryViewService.ListAssociationGroups`. `ListReservations` still answers `UNIMPLEMENTED`. There is no relay (sub-project 21), no TE agent change and no client (package 7).

## What changed

- `internal/registry/group`: `Service`, `View`, validation, counters. `internal/registry/caller` is new: the caller identity (`x-ddte-agent` in dev mode, the certificate identity after package 6) and the error helpers, which the bandwidth registry now uses too.
- Migration 004: `association_groups.designated_identity` and an index on `expires_at`. The existing `designated_agent` column holds the address.
- Setting: `--designation-lease` (default 30s, `DDTE_REGISTRY_DESIGNATION_LEASE`).
- `bandwidth.Options.AlsoSweep`: other services' housekeeping on the bandwidth sweep's timer. The server adds the group registry's `Sweep`.
- Separate commit: `WatchPreemptionsResponse.preempting_priority` is `optional`, set only when another reservation caused the preemption.

## How it behaves

- **One statement.** Designate is one `INSERT ... ON CONFLICT DO UPDATE ... WHERE expires_at <= $now OR (same identity and address) RETURNING`. A returned row means the asker holds the group; no row means another agent does, and the holder is then read. Two agents asking at once get the same answer and exactly one sees `designated_by_caller`.
- **Bound to the caller.** The designation stores the identity and the address. Renew updates only a row where both match; another identity sending the holder's address, or the holder's identity with another address, gets `held = false`. Designate treats the same pair as the holder.
- **Holder asks again:** `designated_by_caller = true`, expiry extended, `designated_at` kept.
- **Lease.** `expires_at = now + lease`; expired once `now >= expires_at`. `renew_interval` is a third of the lease. Renew extends a lapsed designation nobody took, returns false when another agent holds the group or none exists, and never creates one. GetDesignation returns unset for none or expired.
- **One clock.** Every time is the store's injected clock, passed as a SQL parameter.
- **Operator view.** Groups in key order, optional `tenant` filter, keyset paging (`page_size` default 100, at most 1000; the token is opaque). Expired designations are listed until the sweep deletes them; the response has no expired flag, so the reader compares `expires_at` with now.
- **Sweep.** Deletes designations expired for longer than `--event-retention`, in batches of 100.
- **Bounds** (constants in `group.go`): tenant and ID 256 bytes, address 300 bytes and `host:port` with a port from 1 to 65535; type DISJOINT or CO_ROUTED.
- **Counters** (`Metrics.Snapshot`, provisional names): granted, takeovers, renewals held, renewals lost, pruned. Granted and takeovers are told apart by a read of the previous holder inside the same statement, so under a race a count can land in the other bucket; the designation itself is never affected.

## Things to know

- The tenant is whatever the asking agent states; the registry cannot verify it until package 6 gives it an identity to check against.
- A holder whose lease lapsed and who is not replaced keeps the group when it asks or renews; a replaced holder learns it from `held = false` and replays its members to the new holder.

## Tests

Unit: key and address validation, page tokens. Integration (`go test -tags integration -race ./internal/registry/...`, with `DDTE_TEST_POSTGRES_DSN`): 24 concurrent Designate calls agree and one wins; the holder's second call extends the lease; a lapsed designation is taken and the old holder's Renew reports false; a lapsed untaken one is renewed by its holder; another identity cannot renew; GetDesignation for none, held and expired; invalid requests; the sweep prunes in batches; the view lists keys, holders and times with a filter and paging; the sweep hook; the services over real gRPC.
