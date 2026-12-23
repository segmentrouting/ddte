# DDTE roadmap

Status: draft. The brief plans the current milestone, and this file tracks everything after it. Once a milestone has a brief, its rows here link to the brief's work packages, and the brief holds the detail. Each item is a sub-project sized for one engineer or a small group, and its writeup (scope, dependencies, acceptance criteria) is a document in `docs/proposals/`, linked from the table. The HLD (`docs/hld.md`) defines the design; this file only says what can be built, in what order and how we know it is done. Where they disagree, the HLD wins.

Work beyond the current milestone is written down here and in `docs/proposals/` and nowhere else, not in handoffs or exit checklists. A proposal that is only a scope card says "Status: scope only" in its header. A new item gets a row in the table and a proposal. Implementation questions stay in `docs/open-questions.md`, and design questions stay in the Open questions of the design they belong to.

## How to take a sub-project

1. Read `AGENTS.md`, `AGENTS-AUGMENT.md`, the HLD and the brief. They apply to human contributors as well as coding agents.
2. Open an issue that names the sub-project, its owner and the first deliverable. One owner per sub-project.
3. Start from the sub-project's proposal. When the sub-project adds a component, a plugin interface or a new dependency, bring the proposal up to date before code. API changes start in `api/` and are reviewed before the code that uses them.
4. Work in branches and pull requests, one deliverable at a time. A sub-project is done when its acceptance criteria pass in CI.
5. End each deliverable with a handoff in `docs/handoffs/`, as the work packages do.

## When contributors join

Most sub-projects consume the topology service's snapshot and change stream (WP3) or plug into the computation library's graph, solver and encoder interfaces (WP4); both are built. Sub-projects marked **Now** depend only on the protos, the datasets or the lab.

## Release plan

v0.1 is complete (`docs/v0.1-exit.md`). Sub-projects 1a, 1b and 6 moved out of v0.1 into v1.0, and so did writing the Apache AGE graph: v0.1 stores plain Postgres tables and never reads a graph (`docs/decisions.md`, 2026-12-22). The releases in the table come from the HLD's phasing table and the designs in `docs/design/`. v1.0 starts with sub-project 17 (the v0.1 live test showed that GoBMP's 15-minute stream retention loses the topology when the platform restarts), then 1a. Sub-project 19, the endpoint and registry API proposal, comes before any registry code.

## Sub-projects

| # | Sub-project (proposal) | Release | Status | Location | Depends on | Can start |
| --- | --- | --- | --- | --- | --- | --- |
| 1a | [Service Layer BGP-LS feed (WP3b)](proposals/service-layer-feed.md) | v1.0 | Collector and capture mode built; adapter, store change and replay mode not started | `third_party/`, `cmd/ddte-collector-slapi/`, `internal/topology/`, `cmd/ddte-replay/`, `lab/` | WP3 | Vendoring and capture now; collector and adapter after WP3 |
| 1b | [IS-IS LSDB over gNMI](proposals/isis-lsdb-gnmi.md) | v1.0 | Not started | `internal/topology/`, `cmd/ddte-replay/`, `lab/`, `docs/notes/` | WP3 | Capture and mapping note now; adapter after WP3 |
| 1c | [Direct mode for app agents](proposals/topology-feeds.md) | v1.0 (Service Layer direct feed); IS-IS feed later | Proposal accepted and in the HLD; not started | `internal/topology/`, `internal/teagent/`, `api/` | 1a, the topology-feeds proposal; 1b for the IS-IS direct feed | After 1a |
| 2 | [GUI](proposals/gui.md) | Not scheduled | Not started | `ddte-gui` (separate repository) | WP3 | Design now, against replayed datasets |
| 3 | [Python SDK](proposals/python-sdk.md) | v1.1 | Not started | `ddte-sdk-python` (separate repository) | Protos | Now |
| 4 | [Telemetry and measured attributes](proposals/telemetry-measured-attributes.md) | v1.0 | Scope only; IOS XR findings in [traffic accounting](notes/srv6-traffic-accounting.md) | `deploy/`, `internal/enrich/` | WP5 | After WP5 |
| 5 | [Enricher plugins](proposals/enricher-plugins.md) | v1.0 | Not started | `cmd/ddte-enricher-*/` | WP5, plugin interface | After WP5 |
| 6 | [XRd lab and nightly conformance](proposals/xrd-lab-nightly.md) | v1.0 | Not started | `lab/` | WP2; WP6 for the full run | Lab and runner now |
| 7 | [Southbound push](proposals/southbound-push.md) | v1.0 (IOS XR), v1.2 (SONiC) | Not started | `cmd/ddte-programmer-iosxr/` | WP4, push API | After WP4 |
| 8 | [Solvers](proposals/solvers.md) | v1.0 (constrained SPF with bandwidth, disjoint pairs, k-shortest paths) | Not started | `pkg/solvers/` | WP4 interfaces | After WP4 interfaces |
| 9 | [Data-plane agents](proposals/data-plane-agents.md) | v1.1 | Not started | `cmd/ddte-agent-cilium/`, `cmd/ddte-agent-*/` | WP7 | After WP7 |
| 10 | [Agent conformance suite](proposals/agent-conformance-suite.md) | v1.1 | Not started | `lab/conformance/` | WP6 | After WP6 |
| 11 | [Scale and performance](proposals/scale-performance.md) | v1.0 or v1.1 | Not started | `lab/scale/`, `pkg/` benchmarks | WP2 generator, WP4 | Topologies now |
| 12 | [Identity and security](proposals/identity-security.md) | v1.0 | Not started | `internal/identity/`, `deploy/` | WP5 | After WP5 |
| 13 | [Deployment and observability](proposals/deployment-observability.md) | v1.0 (`platform` and `agent-site` charts, high availability packaging, VictoriaMetrics); the rest later | Compose stack and Helm chart exist (v0.1); the rest not started | `deploy/` | WP0 images | Now, in small pieces |
| 14 | [Documentation site](proposals/documentation-site.md) | Not scheduled | Not started | `docs/site/` | Protos, HLD | Now |
| 15 | [Inter-domain topology and egress steering](proposals/inter-domain-egress.md) | Not scheduled | Not started | `internal/topology/`, `pkg/graph/`, `internal/teagent/`, `lab/` | WP3, WP4, sub-project 4 for measured egress | Proposal and lab now; code after WP4 |
| 16 | [Later apps and platform services](proposals/later-apps-platform-services.md) | v1.1 (read-only MCP), v2 (MRC, allocation service, analytics app) | Not started | `cmd/ddte-mrc/`, `cmd/ddte-platform/`, `internal/analytics/` | v1.0 platform | Later, likely the core team |
| 17 | [Topology recovery without full replay](proposals/topology-recovery.md) | v1.0, first | Not started | `internal/topology/`, `cmd/ddte-replay/` | WP3; 1a for the Service Layer part | After WP3 |
| 18 | [Carriers that end on a uA](proposals/carriers-ending-on-ua.md) | v1.0 | Not started | `pkg/` encoders, `lab/e2e/` | The encoder, the Linux lab | Now |
| 19 | [v1.0 endpoint and registry API](proposals/endpoint-registry-api.md) | v1.0, before any registry code | Not started | `api/`, `docs/proposals/` | The HLD and `docs/design/apis.md` | Now |
| 20 | [Bandwidth registry and group registry](proposals/bandwidth-group-registry.md) | v1.0 | Not started | `internal/registry/` | 19, WP5 | After 19 |
| 21 | [WAN TE v1.0 features](proposals/wan-te-v1.md) | v1.0 | Not started | `internal/teagent/`, `pkg/` | 8, 19, 20; 7 for binding SIDs | After 19 and 20 |
| 22 | [High availability](proposals/high-availability.md) | v1.0 | Not started | `deploy/`, `internal/` | 13, 20; 17; 1c | After 20 |
| 23 | [GoBMP connection to NATS without TLS](proposals/gobmp-nats-security.md) | v1.0 | Not started | `deploy/`, GoBMP upstream | None | Now |

Proposals that are not roadmap items are design notes for work already built: `wp3b-slapi-collector.md` (part 1 of sub-project 1a), `wp6-te-agent.md` and `wp7-linux-agent.md`.
