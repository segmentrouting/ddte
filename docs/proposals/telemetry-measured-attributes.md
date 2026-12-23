# Proposal: Telemetry and measured attributes

Status: scope only; the IOS XR findings are in `docs/notes/srv6-traffic-accounting.md`. Roadmap sub-project 4; target release: v1.1. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

This is a platform sub-project. It supplies the measured link utilization that congestion response and tactical optimization (v2) act on; DDTE alone needs no telemetry database, because its bandwidth registry admits against reservable capacity and auto-bandwidth uses the headends' own counters. The telemetry pipeline from the HLD: Telegraf as the reference collector (gNMI input, NATS JetStream output), gnmic as the alternative, VictoriaMetrics for storage, and a writer that turns measured delay and utilization into operator attributes through the attribute API, with source, collection time, TTL and confidence. This is the input that auto-bandwidth will use.

## Depends on

WP5 (attribute registry and operator API).

## Acceptance criteria

Interface counters and measured delay from the XRd lab reach VictoriaMetrics; registered attributes for measured delay and utilization are updated on every link at a configurable interval; values carry provenance and expire by TTL, after which the computation library treats them as absent; a CEL intent template can filter on utilization; dashboards for the pipeline are committed under `deploy/`.
