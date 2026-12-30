# Proposal: High availability

Status: scope only. Roadmap item 22; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

DDTE's failure behavior in `docs/design/deployment.md`, built and tested: TE agents fail over along each client's ordered agent list and rebuild from their topology feed plus client replay; `ddte-registry` and its Postgres replicate synchronously to a standby with automatic failover, and losing the registry releases nothing, with agents keeping the paths they hold; after total storage loss, client refreshes rebuild the bandwidth registry with priority arbitration. DDTE's tests run with no platform. The platform's own high availability (GoBMP as a stateful set, JetStream clustering, the platform's database) is part of the platform's packaging (item 13) and of topology recovery (17). Packaging for DDTE's HA (the charts) is item 13.

## Depends on

Items 13 and 24, and `ddte-registry` (item 20, built) (a TE agent fed by the recorded feed makes the failure tests independent of routers).

## Acceptance criteria

A failure test for each DDTE row of the failure table in `docs/design/deployment.md` passes in the Kubernetes lab with no platform deployed; no reservation is lost or doubled across a database failover; clients that fail over replay and keep their paths without a change.
