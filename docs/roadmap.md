# Roadmap

The roadmap is the plan: one row for each item of work, and for each item one proposal in `docs/proposals/` that says what it covers, what it depends on and how we know it is done. The designs say how things work: the [overview](hld.md), the [DDTE HLD](ddte-hld.md), the [platform HLD](platform-hld.md) and the component designs in `docs/design/`. Where a proposal and a design disagree, the design wins until a reviewed change says otherwise.

## Working on an item

1. **Claim it.** Open an issue that names the item and its owner. One owner per item.
2. **Read its proposal** and the designs it points to. If the work changes a design (a new component, interface, dependency or API), update the proposal and the design first and get that reviewed. Open questions go in the design they belong to; implementation questions go in `docs/open-questions.md`.
3. **Build in small pull requests.** API changes land before the code that uses them. Every commit is signed off (see `CONTRIBUTING.md`).
4. **Finish.** The item is done when its proposal's acceptance criteria pass in CI. Write a short handoff in `docs/handoffs/`, then move the proposal to `docs/archive/proposals/` and the row to the archive's list of completed items.

A new idea gets a row and a proposal, which can start as a short scope card ("Status: scope only").

## Releases

The phasing table in the [overview](hld.md#scope-and-phasing) sets what each release delivers.

| Release | Goal | Items |
| --- | --- | --- |
| v1.0 | Production DDTE for IOS XR headends, with no platform deployed | 1a, 6, 7 (IOS XR), 8, 11, 13 (charts and HA packaging), 18, 20, 21, 22, 24, 25 |
| v1.1 | DDTE with other vendors' routers; the platform's telemetry, enrichers and identity | 1b, 3, 4, 5, 10, 12 |
| v1.2 | DDTE for Cilium hosts and SONiC; read-only MCP | 7 (SONiC), 9, 16 (MCP) |
| v2 | The MRC and analytics apps; auto-bandwidth and tactical optimization | 16 |
| After the v1.0 DDTE core | The platform in its own repository | 27 |
| Not scheduled | | 2, 14, 15 |

Items that can start now, with no unfinished dependency: 1b (vendor captures), 3, 6, 11 (test topologies), 14 and 18.

## Items

| # | Item (proposal) | For | Release | Status | Depends on |
| --- | --- | --- | --- | --- | --- |
| 1a | [Service Layer feed for TE agents](proposals/service-layer-feed.md) | DDTE | v1.0 | In progress: the capture tool and vendored protos are built | |
| 1b | [IS-IS LSDB over gNMI, a TE agent feed](proposals/isis-lsdb-gnmi.md) | DDTE | v1.1 | Not started | 1a |
| 2 | [GUI](proposals/gui.md) | Platform | Not scheduled | Not started | |
| 3 | [Python SDK](proposals/python-sdk.md) | DDTE | v1.1 | Not started | |
| 4 | [Telemetry and measured attributes](proposals/telemetry-measured-attributes.md) | Platform | v1.1 | Not started | |
| 5 | [Enricher plugins](proposals/enricher-plugins.md) | Platform | v1.1 | Not started | |
| 6 | [XRd lab and nightly conformance](proposals/xrd-lab-nightly.md) | Both | v1.0 | Not started | |
| 7 | [Southbound push](proposals/southbound-push.md) | DDTE | v1.0 (IOS XR), v1.2 (SONiC) | Not started | |
| 8 | [Solvers](proposals/solvers.md) | DDTE | v1.0 | Not started | |
| 9 | [Data-plane agents](proposals/data-plane-agents.md) | DDTE | v1.2 | Not started | |
| 10 | [Agent conformance suite](proposals/agent-conformance-suite.md) | DDTE | v1.1 | Not started | |
| 11 | [Scale and performance](proposals/scale-performance.md) | Both | v1.0 | Not started | |
| 12 | [Identity and security](proposals/identity-security.md) | Platform | v1.1 | Not started | |
| 13 | [Deployment and observability](proposals/deployment-observability.md) | Both | v1.0 (charts, HA packaging), later (the rest) | In progress: the Compose stack and Helm chart exist | 20 |
| 14 | [Documentation site](proposals/documentation-site.md) | Both | Not scheduled | Not started | |
| 15 | [Inter-domain topology and egress steering](proposals/inter-domain-egress.md) | Platform | Not scheduled | Not started | 4 |
| 16 | [Later apps and platform services](proposals/later-apps-platform-services.md) | Platform | v1.2 (MCP), v2 (MRC, analytics, allocation) | Not started | |
| 18 | [Carriers that end on a uA](proposals/carriers-ending-on-ua.md) | DDTE | v1.0 | Not started | |
| 20 | [ddte-registry](proposals/ddte-registry.md) | DDTE | v1.0 | In progress: packages 0 to 4 built; 5 in progress | |
| 21 | [DDTE v1.0 features](proposals/ddte-v1.md) | DDTE | v1.0 | Not started | 1a, 8, 20, 24; 7 for binding SIDs |
| 22 | [High availability](proposals/high-availability.md) | DDTE | v1.0 | Not started | 13, 20, 24 |
| 24 | [The recorded feed for TE agents](proposals/recorded-feed.md) | DDTE | v1.0 | Not started | 1a |
| 25 | [End-to-end test of DDTE with no platform](proposals/ddte-e2e-no-platform.md) | DDTE | v1.0 | Not started | 20, 24 |
| 27 | [Move the platform to its own repository](proposals/platform-repository.md) | Platform | After the v1.0 DDTE core | Not started | 20, 24, 25 |

Item numbers are never reused. Completed items (17, 19, 23, 26) and retired ones (1c) are listed in the [archive](archive/README.md#completed-roadmap-items).
