# DDTE roadmap

Status: draft. The brief plans the current milestone, and this file tracks everything after it. Once a milestone has a brief, its rows here link to the brief's work packages, and the brief holds the detail. Each item is a sub-project sized for one engineer or a small group, and its writeup (scope, dependencies, acceptance criteria) is a document in `docs/proposals/`, linked from the table. The HLD (`docs/hld.md`) defines the design; this file only says what can be built, in what order and how we know it is done. Where they disagree, the HLD wins. The HLD's "DDTE and the platform" section sets the split used here: DDTE is the app and runs on its own, and the platform is optional and never a dependency of DDTE. The **Part** column says which side each item belongs to.

Work beyond the current milestone is written down here and in `docs/proposals/` and nowhere else, not in handoffs or exit checklists. A proposal that is only a scope card says "Status: scope only" in its header. A new item gets a row in the table and a proposal. Implementation questions stay in `docs/open-questions.md`, and design questions stay in the Open questions of the design they belong to.

## How to take a sub-project

1. Read `AGENTS.md`, `AGENTS-AUGMENT.md`, the HLD and the brief. They apply to human contributors as well as coding agents.
2. Open an issue that names the sub-project, its owner and the first deliverable. One owner per sub-project.
3. Start from the sub-project's proposal. When the sub-project adds a component, a plugin interface or a new dependency, bring the proposal up to date before code. API changes start in `api/` and are reviewed before the code that uses them.
4. Work in branches and pull requests, one deliverable at a time. A sub-project is done when its acceptance criteria pass in CI.
5. End each deliverable with a handoff in `docs/handoffs/`, as the work packages do. When the milestone ships, its handoffs move to `docs/archive/`.

## When contributors join

Most DDTE sub-projects plug into the computation library's graph, solver and encoder interfaces (WP4, built) and take topology from a TE agent feed (1a, 24); platform sub-projects consume the topology service (WP3, built). Sub-projects marked **Now** depend only on the protos, the datasets or the lab.

## Release plan

v0.1 is complete (the live lab evidence is in `docs/handoffs/v0.1.md`). In v0.1 the TE agent took its topology from the platform. From v1.0, DDTE's part never depends on the platform's, and DDTE with the platform is a separate, tested configuration. Sub-projects 1a, 1b and 6 moved out of v0.1, and so did writing the Apache AGE graph, now v1.1: v0.1 stores plain Postgres tables and never reads a graph (`docs/decisions.md`, 2026-12-22). The releases in the table come from the HLD's phasing table and the designs in `docs/design/`. v1.0 is DDTE: its exit criterion is production-ready DDTE with no platform deployed. The platform items in v1.0 are 17, the platform's topology recovery, and 23, GoBMP's NATS security, and v0.1's integration of DDTE with the platform keeps working. Telemetry (4), enricher plugins (5), identity providers and tenants (12) and the AGE graph move to v1.1, and the Cilium agent (9) and read-only MCP (16) to v1.2. v1.0 starts with sub-project 17 (the v0.1 live test showed that GoBMP's stream retention loses the platform's topology when it restarts), then 1a. Sub-project 19, the endpoint and registry API proposal, comes before any registry code. Sub-project 26, the boundary lint rule, is first in line because everything after it relies on the split. Congestion response and tactical optimization (v2) need the platform's telemetry (sub-project 4), because they act on measured link utilization; DDTE's bandwidth registry admits against reservable capacity and needs no telemetry database, and auto-bandwidth needs only the headends' own counters.

## Sub-projects

| # | Sub-project (proposal) | Part | Release | Status | Location | Depends on | Can start |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 1a | [Service Layer feed for TE agents (WP3b)](proposals/service-layer-feed.md) | DDTE | v1.0 | Capture tool and vendored protos built; the adapter and the agent feed not started | `third_party/`, `cmd/ddte-collector-slapi/`, `internal/slapi/`, `internal/teagent/`, the adapters | The capture (done); the feed interface in [topology feeds](proposals/topology-feeds.md) | Adapter and mapping now; agent feed after the feed interface |
| 1b | [IS-IS LSDB over gNMI, a TE agent feed](proposals/isis-lsdb-gnmi.md) | DDTE | v1.1 | Not started; a capture from each vendor comes first | the adapters, `internal/teagent/`, `lab/`, `docs/notes/` | 1a (feed interface) | Captures and mapping notes now |
| 1c | Retired: agent feeds are the only mode; the feed interface is part of 1a ([topology feeds](proposals/topology-feeds.md)) | DDTE | Retired | Folded into 1a | - | - | - |
| 2 | [GUI](proposals/gui.md) | Platform | Not scheduled | Not started | `ddte-gui` (separate repository) | WP3 | Design now, against replayed datasets |
| 3 | [Python SDK](proposals/python-sdk.md) | DDTE | v1.1 | Not started | `ddte-sdk-python` (separate repository) | Protos | Now |
| 4 | [Telemetry and measured attributes](proposals/telemetry-measured-attributes.md) | Platform | v1.1 | Scope only; IOS XR findings in [traffic accounting](notes/srv6-traffic-accounting.md); feeds congestion response and tactical optimization (v2) | `deploy/`, `internal/enrich/` | WP5 | After WP5 |
| 5 | [Enricher plugins](proposals/enricher-plugins.md) | Platform | v1.1 | Not started | `cmd/ddte-enricher-*/` | WP5, plugin interface | After WP5 |
| 6 | [XRd lab and nightly conformance](proposals/xrd-lab-nightly.md) | Both | v1.0 | Not started | `lab/` | WP2; WP6 for the full run | Lab and runner now |
| 7 | [Southbound push](proposals/southbound-push.md) | DDTE | v1.0 (IOS XR), v1.2 (SONiC) | Not started | `cmd/ddte-programmer-iosxr/` | WP4, push API | After WP4 |
| 8 | [Solvers](proposals/solvers.md) | DDTE | v1.0 (constrained SPF with bandwidth, disjoint pairs, k-shortest paths) | Not started | `pkg/solvers/` | WP4 interfaces | After WP4 interfaces |
| 9 | [Data-plane agents](proposals/data-plane-agents.md) | DDTE | v1.2 | Not started | `cmd/ddte-agent-cilium/`, `cmd/ddte-agent-*/` | WP7 | After WP7 |
| 10 | [Agent conformance suite](proposals/agent-conformance-suite.md) | DDTE | v1.1 | Not started | `lab/conformance/` | WP6 | After WP6 |
| 11 | [Scale and performance](proposals/scale-performance.md) | Both | v1.0 or v1.1 | Not started | `lab/scale/`, `pkg/` benchmarks | WP2 generator, WP4 | Topologies now |
| 12 | [Identity and security](proposals/identity-security.md) | Platform | v1.1 | Not started | `internal/identity/`, `deploy/` | WP5 | After WP5 |
| 13 | [Deployment and observability](proposals/deployment-observability.md) | Both | v1.0 (the `ddte-registry` and `agent-site` charts, with and without the platform; the `platform` chart without VictoriaMetrics, which comes with telemetry in v1.1; HA); the rest later | Compose stack and Helm chart exist (v0.1); the rest not started | `deploy/` | WP0 images | Now, in small pieces |
| 14 | [Documentation site](proposals/documentation-site.md) | Both | Not scheduled | Not started | `docs/site/` | Protos, HLD | Now |
| 15 | [Inter-domain topology and egress steering](proposals/inter-domain-egress.md) | Platform | Not scheduled | Not started | `internal/topology/`, `pkg/graph/`, `internal/teagent/`, `lab/` | WP3, WP4, sub-project 4 for measured egress | Proposal and lab now; code after WP4 |
| 16 | [Later apps and platform services](proposals/later-apps-platform-services.md) | Platform | v1.2 (read-only MCP), v2 (MRC, allocation service, analytics app) | Not started | `cmd/ddte-mrc/`, `cmd/ddte-platform/`, `internal/analytics/` | v1.0 platform | Later, likely the core team |
| 17 | [Topology recovery for the platform's BMP feed](proposals/topology-recovery.md) | Platform | v1.0, first | Built: the platform creates the `goBMP` stream, and the adapter handles a BMP peer-down; a question on the stream's age is open | `internal/topology/`, `internal/platform/`, `deploy/` | WP3 | Now |
| 18 | [Carriers that end on a uA](proposals/carriers-ending-on-ua.md) | DDTE | v1.0 | Not started | `pkg/` encoders, `lab/e2e/` | The encoder, the Linux lab | Now |
| 19 | [v1.0 endpoint and registry API](proposals/endpoint-registry-api.md) | DDTE | v1.0, before any registry code | Built: the `api/` change is merged (`docs/handoffs/api-v1.md`); the link-key test moved to 1a | `api/`, `docs/proposals/` | The HLD and `docs/design/apis.md` | Now |
| 20 | [ddte-registry: bandwidth registry, group registry, intent templates and the color map, basic policy](proposals/ddte-registry.md) | DDTE | v1.0 | In progress: packages 0 to 4 built (API additions, skeleton and store, bandwidth core, streams and expiry, group registry); the intent template service is in `ddte-platform` today | `cmd/ddte-registry/`, `internal/registry/` | 19, 26 | After 19 |
| 21 | [DDTE v1.0 features](proposals/ddte-v1.md) | DDTE | v1.0 | Not started | `internal/teagent/`, `pkg/` | 8, 19, 20, 1a, 24; 7 for binding SIDs | After 19 and 20 |
| 22 | [High availability](proposals/high-availability.md) | DDTE | v1.0 | Not started | `deploy/`, `internal/` | 13, 20, 24 | After 20 |
| 23 | [GoBMP connection to NATS over mutual TLS](proposals/gobmp-nats-security.md) | Platform | v1.0 | Built: goBMP uses mutual TLS with its own certificate, which NATS limits to `gobmp.>`, and the plain-client option is gone; the live lab re-run passed on 2026-12-28 (`docs/handoffs/gobmp-nats-mtls.md`); the Helm smoke fails at `natscheck` and is being fixed | `deploy/`, GoBMP upstream | None | Now |
| 24 | [The recorded feed for TE agents](proposals/recorded-feed.md) | DDTE | v1.0 | Not started; the first inputs, the captures in `lab/datasets/srv6-labs-22/slapi/`, exist | `internal/teagent/`, `lab/datasets/` | 1a | After the feed interface |
| 25 | [End-to-end test of DDTE with no platform](proposals/ddte-e2e-no-platform.md) | DDTE | v1.0 | Not started; the existing test with the platform stays | `lab/e2e/` | 24, 20 | After 24 and 20 |
| 26 | [DDTE and platform boundary lint rule](proposals/boundary-lint.md) | Both | Now | Built: the depguard rule in `.golangci.yml` covers production code; DDTE tests that start the platform move out with 25 | `.golangci.yml`, `AGENTS.md` | None | Now |
| 27 | [Move the platform to its own repository](proposals/platform-repository.md) | Platform | After the v1.0 DDTE core runs without the platform | Not started | the repository | 20, 24, 25, 26 | After the v1.0 DDTE core |

Proposals that are not roadmap items are design notes for work already built: `wp3b-slapi-collector.md` (part 1 of sub-project 1a), `wp6-te-agent.md` and `wp7-linux-agent.md`.
