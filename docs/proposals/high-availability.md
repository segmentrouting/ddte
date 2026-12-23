# Proposal: High availability

Status: scope only. Roadmap sub-project 22; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

The failure behavior in `docs/design/deployment.md`, built and tested: agents fail over along each client's ordered agent list and rebuild from a snapshot plus client replay; Postgres replication with automatic failover, and recovery of the bandwidth registry after storage loss from client refreshes with priority arbitration; JetStream clustering, with agents reloading a snapshot after missing changes; platform services in an active-standby pair with the registries replicating synchronously to a standby; and the platform-unavailable cases for agents on the platform feed and in direct mode. Packaging for HA (the charts, VictoriaMetrics) is sub-project 13.

## Depends on

Sub-projects 13 and 20; 17 for topology recovery; 1c for direct mode.

## Acceptance criteria

A failure test for every row of the failure table in `docs/design/deployment.md` passes in the Kubernetes lab; no reservation is lost or doubled across a database failover; clients that fail over replay and keep their paths without a change.
