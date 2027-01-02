# Proposal: A read-only topology view on the TE agent

Status: scope only. Roadmap item 29; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

An operator can read the topology a TE agent holds, and the state of its feed, with no platform deployed. Today a TE agent on the Service Layer feed shows its topology only through the dev-mode dump (`--dev --topology-dump`, written on `SIGUSR1`), which is a debugging aid, not an operator interface. `ddtectl topology show` reads the platform, so in a deployment with no platform (the v1.0 target, and quickstart option 2) the operator has no supported way to see what DDTE computes against.

- **The topology.** The TE agent serves the platform's read API, `ddte.topology.v1alpha1.TopologyService` `GetSnapshot`, on its existing mTLS listener, from its own graph. Serving the same service and messages means `ddtectl topology show` and its `nodes`, `links`, `prefixes` and `-o json` views work against either, with no second renderer, and `lab/tools/topocompare` compares the two through the same client. Whether the agent also serves `WatchChanges` in v1.0 (the GUI, item 2, would want it) is an open question.
- **The feed's state.** A small read-only status call: the active feed, ready or not and why, frozen and since when, the sequence, and per Service Layer router its state, the time since its last `End`, and its counters. This is what the dump's header carries today. The epoch stays out: it is for the clients the agent answers. `ddtectl` shows it (for example `ddtectl agent status`).
- **Who may call it.** Operator certificates only: the principals the policy marks `operator: true`, as the registry does for intent templates. Endpoint certificates are refused, as the 2026-12-14 decision requires ("the Endpoint API must never expose topology"). In dev mode the same rule holds.
- **`ddtectl`.** A way to point `topology` and `agent status` at a TE agent instead of the platform (a flag or an environment variable, for example `DDTE_CTL_AGENT`, which the Compose `ctl` service already sets), using the operator certificate.
- **The dump.** It stays, in dev mode only, for debugging. The quickstart's option 2 moves from the dump to `ddtectl topology show` against the TE agent.

Out of scope: writes of any kind (operator attributes stay with the platform), and metrics export, which is item 13.

## Depends on

Item 1a (done): the TE agent's graph, the feed status the dump already serializes, and the policy's operator principals. Related: item 2 (GUI) would build on this view; item 13 (deployment and observability) exports the same counters as metrics.

## Acceptance criteria

Against a TE agent with no platform, `ddtectl topology show`, its `nodes`, `links` and `prefixes` views and `-o json` give the same result as against the platform on the same network, checked in CI with `topocompare` on the 7-node capture through the fake Service Layer server. `ddtectl agent status` shows each router's state, and shows the frozen state and its time when every source is lost. An endpoint certificate is refused with `PERMISSION_DENIED` on both calls. Quickstart option 2 uses `ddtectl` against the TE agent instead of the dump.
