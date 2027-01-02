# Proposal: DDTE v1.0 features

Status: scope only. Roadmap item 21; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

The DDTE features the HLD assigns to v1.0, on top of the v0.1 single-destination requests: path diversity for association groups (computed by the designated TE agent with the disjoint-pair solvers of item 8); guaranteed bandwidth, reserved in the bandwidth registry; weighted segment lists, when one path lacks the capacity, with the per-link reservation derived from the weights; association groups; colors mapped to intent templates through `ddte-registry`, so a headend that asks by color gets its intent template's constraint profile; and binding SIDs for tier-2 endpoints (and the same delivery to tier-3 endpoints, as `docs/design/security.md` describes), where the endpoint receives a binding SID and the headend or gateway holds the explicit path. All of it runs with no platform. Congestion response and tactical optimization are v2 and need the platform's telemetry (measured link utilization); auto-bandwidth needs only the headends' own counters.

## Depends on

Items 19 and 20 (the API and `ddte-registry`, both built); 8 (solvers); 7 (southbound push, for binding SIDs on IOS XR headends); 24 (the recorded feed; the agent's Service Layer feed, item 1a, is built, with the epoch and fail-static that a client's replay and a frozen topology rely on); the encoder (WP4).

## Acceptance criteria

Each feature has TE scenarios in the brief style with expectations from an independent oracle; reservations show in the bandwidth registry; a disjoint group reports the diversity achieved; a colored request resolves to the configured intent template; the v1.0 brief defines the rest.
