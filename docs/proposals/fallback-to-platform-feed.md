# Proposal: Fallback to the platform's feed

Status: scope only. Roadmap item 28; target release: v1.1. `docs/roadmap.md` tracks it; this file is its writeup. It was package 5 of item 1a (`docs/archive/proposals/service-layer-feed.md`).

## Scope

A TE agent that has both the Service Layer feed and the platform's topology feed configured uses the platform's when no Service Layer source is available, and goes back when one returns. Until this item is built, the behavior when every Service Layer source is lost is fail-static: the agent keeps the topology it has, frozen, answers for the paths it has handed out and refuses new computations with `REASON_DRAINING` (`docs/decisions.md`, roadmap 1a, fail-static). That stays the behavior with no platform feed configured, and is what the fallback's switch is compared against.

When every Service Layer source has been down past its hold-down and the platform feed is configured, the agent switches to it, reports it, and switches back when a Service Layer source reaches an `End`. A switch rebuilds the graph from the new source, so every path is rechecked, and starts a new epoch (`TopologyBuilder.Activate` already does both). Open questions for this item: whether the switch happens at the hold-down or after the freeze has lasted some configured time; whether the agent takes the platform's graph while it is frozen, given that the platform's topology may be older than the frozen one; and what the platform feed does today when the platform itself is lost (it keeps the last graph, forever, with no frozen state, no reason and no metric, which `docs/handoffs/service-layer-feed.md` reports).

## Depends on

Item 1a (the feed interface, the epoch, fail-static), all built.

## Acceptance criteria

On an injected clock, with every Service Layer source lost past its hold-down and the platform feed configured, the agent switches to the platform's feed, reports the switch in its readiness and logs, and returns to the Service Layer when a source reaches an `End`. Paths held across a switch are rechecked, and only those that changed are replaced. A client polling with the old epoch has every listed path rechecked. With no platform feed configured the agent freezes, as before.
