# Roadmap

Each roadmap item is articulated first as a proposal in `docs/proposals/`, which says what the roadmap item covers, proposes a target release, lists dependencies, and describes how we will know it is complete. The HLDs and component designs in `docs/design/` describe how things should work. Where a proposal and a design disagree, the design wins until a reviewed change says otherwise.

## Working on an item

1. **Claim it.** Open an issue that names the item and its owner. One owner per item.
2. **Read its proposal** and the designs it points to. If the work changes a design (a new component, interface, dependency or API), update the proposal and the design first and get that reviewed. Open questions go in the design they belong to; implementation questions go in `docs/open-questions.md`.
3. **Build in small pull requests.** API changes land before the code that uses them. Every commit is signed off (see `CONTRIBUTING.md`).
4. **Finish.** The item is done when its proposal's acceptance criteria pass in CI. Write a short handoff in `docs/handoffs/`, then move the proposal to `docs/archive/proposals/` and the row to the archive's list of completed items.

A new idea gets a proposal and a row. The proposal can start as a short scope card; its first line gives its status and the release it proposes (for example, "Status: scope only. Roadmap item 28; target release: v1.1."). The maintainers agree the release when they add the row, and the item is listed under that release below.

## Items by release

The phasing table in the [overview](hld.md#scope-and-phasing) sets what each release delivers. An item that spans releases is listed under its first.

Items that can start now, with no unfinished dependency: 1b (vendor captures), 3, 6 (the nightly job), 8, 11 (test topologies), 14, 18, 24, 28 and 29.

### v1.0

Production DDTE for IOS XR headends, with no platform deployed.

| # | Item (proposal) | For | Status | Depends on |
| --- | --- | --- | --- | --- |
| 6 | [XRd lab and nightly conformance](proposals/xrd-lab-nightly.md) | Both | In progress: the 7-node XRd lab is in srv6-labs (`2-use-case-topologies/ddte`); the nightly job is not started |  |
| 7 | [Southbound push](proposals/southbound-push.md) (IOS XR; SONiC in v1.2) | DDTE | Not started: who asks for a headend's paths (operator intent, or the headend over PCEP) is to be decided first |  |
| 8 | [Solvers](proposals/solvers.md) | DDTE | Not started |  |
| 11 | [Scale and performance](proposals/scale-performance.md) | Both | Not started |  |
| 13 | [Deployment and observability](proposals/deployment-observability.md) (charts and HA packaging; the rest later) | Both | In progress: the Compose stack and Helm chart run DDTE with `ddte-registry` on its own Postgres and mTLS for the registry and the TE agent; the three charts, high availability packaging and the rest are not started |  |
| 18 | [Carriers that end on a uA](proposals/carriers-ending-on-ua.md) | DDTE | Not started |  |
| 21 | [DDTE v1.0 features](proposals/ddte-v1.md) | DDTE | Not started; the agent's Service Layer feed it runs on is built (item 1a) | 8, 24; 7 for binding SIDs |
| 22 | [High availability](proposals/high-availability.md) | DDTE | Not started | 13, 24 |
| 24 | [The recorded feed for TE agents](proposals/recorded-feed.md) | DDTE | In progress: the plan is in the proposal; package 1 (push deduplication, and a recheck when a replacement is adopted) is built; packages 2 to 7 are not started. Item 1a is done, and the decoder, the feed interface and the fake Service Layer server it reuses are built |  |
| 25 | [End-to-end test of DDTE with no platform](proposals/ddte-e2e-no-platform.md) | DDTE | Not started | 24 |
| 29 | [A read-only topology view on the TE agent](proposals/agent-topology-view.md) | DDTE | Plan in review: the plan is in the proposal; no code yet. Item 1a is done, and the agent's graph, its feed status and the policy's operator principals are built |  |

### v1.1

DDTE with other vendors' routers; the platform's telemetry, enrichers and identity.

| # | Item (proposal) | For | Status | Depends on |
| --- | --- | --- | --- | --- |
| 1b | [IS-IS LSDB over gNMI, a TE agent feed](proposals/isis-lsdb-gnmi.md) | DDTE | Not started; can start now: item 1a is done, and the feed interface, the source tracking and the Service Layer feed it follows are built |  |
| 3 | [Python SDK](proposals/python-sdk.md) | DDTE | Not started |  |
| 4 | [Telemetry and measured attributes](proposals/telemetry-measured-attributes.md) | Platform | Not started |  |
| 5 | [Enricher plugins](proposals/enricher-plugins.md) | Platform | Not started |  |
| 10 | [Agent conformance suite](proposals/agent-conformance-suite.md) | DDTE | Not started |  |
| 12 | [Identity and security](proposals/identity-security.md) | Platform | Not started |  |
| 28 | [Fallback to the platform's feed](proposals/fallback-to-platform-feed.md) | DDTE | Not started; until it is built, the agent freezes its topology when every Service Layer source is lost | 1a (done) |
| 30 | [A recorded feed from a GoBMP dataset](proposals/recorded-gobmp-dataset.md) | DDTE | Not started; the GoBMP decoder moves DDTE-side first | 24 |

### v1.2

DDTE for Cilium hosts and SONiC; read-only MCP.

| # | Item (proposal) | For | Status | Depends on |
| --- | --- | --- | --- | --- |
| 9 | [Data-plane agents](proposals/data-plane-agents.md) | DDTE | Not started |  |
| 16 | [Later apps and platform services](proposals/later-apps-platform-services.md) (MCP in v1.2; MRC, analytics and allocation in v2) | Platform | Not started |  |

Also in v1.2: the SONiC part of item 7.

### v2

The MRC and analytics apps; auto-bandwidth and tactical optimization.

The v2 part of item 16 (listed under v1.2). Auto-bandwidth and tactical optimization get their own items when v2 planning starts.

### After the v1.0 DDTE core

The platform moves to its own repository.

| # | Item (proposal) | For | Status | Depends on |
| --- | --- | --- | --- | --- |
| 27 | [Move the platform to its own repository](proposals/platform-repository.md) | Platform | Not started | 24, 25 |

### Not scheduled

| # | Item (proposal) | For | Status | Depends on |
| --- | --- | --- | --- | --- |
| 2 | [GUI](proposals/gui.md) | Platform | Not started |  |
| 14 | [Documentation site](proposals/documentation-site.md) | Both | Not started |  |
| 15 | [Inter-domain topology and egress steering](proposals/inter-domain-egress.md) | Platform | Not started | 4 |

Item numbers are stable IDs: they are never reused or changed, so references in commits, pull requests, decisions and handoffs keep their meaning. When an item moves to another release, its row moves and its number stays. Completed items (1a, 17, 19, 20, 23, 26) and retired ones (1c) are listed in the [archive](archive/README.md#completed-roadmap-items).
