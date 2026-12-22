# DDTE roadmap: sub-projects for contributors

Status: draft. This file lists work that can be picked up alongside the v0.1 work packages in `docs/briefs/v0.1.md`. Each sub-project is sized for one engineer or a small group. The HLD (`docs/hld.md`) defines the design; this file only says what can be built, in what order and how we know it is done. Where they disagree, the HLD wins.

## How to take a sub-project

1. Read `AGENTS.md`, `AGENTS-AUGMENT.md`, the HLD and the brief. They apply to human contributors as well as coding agents.
2. Open an issue that names the sub-project, its owner and the first deliverable. One owner per sub-project.
3. Start with a short design note in `docs/proposals/` when the sub-project adds a component, a plugin interface or a new dependency. API changes start in `api/` and are reviewed before the code that uses them.
4. Work in branches and pull requests, one deliverable at a time. A sub-project is done when its acceptance criteria pass in CI.
5. End each deliverable with a handoff in `docs/handoffs/`, as the work packages do.

## When contributors join

Most sub-projects consume the topology service's snapshot and change stream (WP3) or plug into the computation library's graph, solver and encoder interfaces (WP4). Contributors join once WP3 is complete and the WP4 interfaces are fixed. Sub-projects marked **Now** depend only on the protos, the datasets or the lab, and can start earlier.

## Scheduled for v1.0

Sub-project 1a (the Service Layer BGP-LS feed, which is WP3b of the v0.1 brief), sub-project 1b (IS-IS LSDB over gNMI) and sub-project 6 (the nightly XRd conformance job and its live comparison) are moved out of v0.1 and into v1.0. v0.1's live lab test is manual and uses GoBMP only. Writing the Apache AGE graph is also v1.0: v0.1 stores plain Postgres tables and never reads a graph (`docs/decisions.md`, 2026-12-22).

## Summary

| # | Sub-project | Location | Depends on | Can start |
| --- | --- | --- | --- | --- |
| 1a | Service Layer BGP-LS feed (WP3b, v1.0) | `third_party/`, `cmd/ddte-collector-slapi/`, `internal/topology/`, `cmd/ddte-replay/`, `lab/` | WP3 | Vendoring and capture now; collector and adapter after WP3 |
| 1b | IS-IS LSDB over gNMI (networks without BGP-LS) | `internal/topology/`, `cmd/ddte-replay/`, `lab/`, `docs/notes/` | WP3 | Capture and mapping note now; adapter after WP3 |
| 1c | Direct mode for app agents | `internal/topology/`, `internal/teagent/`, `api/` | 1a, the topology-feeds proposal; 1b for the IS-IS direct feed | After 1a |
| 2 | GUI | `ddte-gui` (separate repository) | WP3 | Design now, against replayed datasets |
| 3 | Python SDK | `ddte-sdk-python` (separate repository) | Protos | Now |
| 4 | Telemetry and measured attributes | `deploy/`, `internal/enrich/` | WP5 | After WP5 |
| 5 | Enricher plugins | `cmd/ddte-enricher-*/` | WP5, plugin interface | After WP5 |
| 6 | XRd lab and nightly conformance | `lab/` | WP2; WP6 for the full run | Lab and runner now |
| 7 | Southbound push | `cmd/ddte-programmer-iosxr/` | WP4, push API | After WP4 |
| 8 | Solvers | `pkg/solvers/` | WP4 interfaces | After WP4 interfaces |
| 9 | Data-plane agents | `cmd/ddte-agent-cilium/`, `cmd/ddte-agent-*/` | WP7 | After WP7 |
| 10 | Agent conformance suite | `lab/conformance/` | WP6 | After WP6 |
| 11 | Scale and performance | `lab/scale/`, `pkg/` benchmarks | WP2 generator, WP4 | Topologies now |
| 12 | Identity and security | `internal/identity/`, `deploy/` | WP5 | After WP5 |
| 13 | Deployment and observability | `deploy/` | WP0 images | Now, in small pieces |
| 14 | Documentation site | `docs/site/` | Protos, HLD | Now |
| 15 | Inter-domain topology and egress steering | `internal/topology/`, `pkg/graph/`, `internal/teagent/`, `lab/` | WP3, WP4, sub-project 4 for measured egress | Proposal and lab now; code after WP4 |
| 16 | Later apps and platform services | `cmd/ddte-mrc/`, `cmd/ddte-platform/`, `internal/analytics/` | v1.0 platform | Later, likely the core team |

## Sub-projects

### 1a. Service Layer BGP-LS feed (WP3b, v1.0)

**Scope.** The IOS XR topology feed: a collector subscribes to the Service Layer API's `SLBgplsTopo.SLBgplsTopoNotifStream` and publishes the messages, with the Start and End markers, to NATS JetStream; an SL-API adapter in the topology service normalizes them into the same model and keys as the GoBMP adapter. It replaces the earlier plan of BGP-LS over gNMI, because the IOS XR operational YANG path returns raw NLRI bytes. GoBMP remains the source for BGP unicast and peers. The work package is defined in `docs/briefs/v0.1.md` (WP3b).

**Depends on.** WP3, and the vendored protos in `third_party/cisco-service-layer/`. A capture of the 22-node lab and the mapping note can come first.

**Acceptance criteria.** The vendored protos match their pinned upstream commit, checked in CI. `docs/notes/slapi-bgpls-mapping.md` sets out the mapping from a capture, including bandwidth (4-byte float, bytes per second, to bps), IGP metric of 1 to 3 bytes, raw flag bit fields, extended admin group bit 0 as the least significant bit, and the delay anomalous flag kept. On Start and End the topology service marks and sweeps per source, and unchanged data applies as no-ops. The replay collector has a Service Layer capture mode. GoBMP replay and Service Layer replay of srv6-labs-22 produce identical graph state, apart from fields only one source carries, which the note lists. Service Layer types appear only in the collector and the adapter.

### 1b. IS-IS LSDB over gNMI (networks without BGP-LS)

**Scope.** A second, independent topology source: the routers' own IS-IS link-state database, streamed with gnmic to NATS JetStream and normalized by a new adapter in the topology service, beside the GoBMP adapter. It works where BGP-LS is not deployed, including FRR/Linux labs. Subscriptions go to one or two Level 1-2 routers per Level 1 area, which together hold every level's database; in srv6-labs-22 that is xrd15 and xrd16. The YANG model is OpenConfig where it covers SRv6 locators and uN SIDs, End.X sub-TLVs with the B flag, Flex-Algo definitions, application-specific link attributes and node MSD; otherwise the IOS XR native IS-IS operational model.

**Depends on.** WP3 (topology model and store). The capture and the mapping note can be done first.

**Acceptance criteria.** A gnmic capture with one link flap is committed under `lab/datasets/srv6-labs-22/gnmi/`. `docs/notes/isis-lsdb-mapping.md` sets out the mapping in the style of the Jalapeno note, including which gnmic output format carries deletes. The adapter builds links only from IS neighbor entries both ends report, handles LAN pseudonodes, merges the same LSP from several subscriptions by sequence number, and treats purges and expiry as deletes. A configured domain ID per IS-IS instance gives Node keys identical to the BGP-LS feed. Replaying the LSDB capture and the GoBMP dataset of srv6-labs-22 produces the same graph, element for element, apart from fields only one source carries, which the note lists. DDTE contains no gNMI client code.

### 1c. Direct mode for app agents

**Scope.** Agents that take topology straight from the network, as `docs/proposals/topology-feeds.md` describes: adapters as embeddable libraries, shared source tracking with mark and sweep, the agent's feed interface with platform fallback, the attribute stream and topology epochs (API changes), the Service Layer direct feed for IOS XR (v1.0), and later an IS-IS link-state database direct feed for other vendors, with gnmic beside the agent and the IS-IS adapter from sub-project 1b. DDTE does not build its own BGP-LS speaker.

**Depends on.** Sub-project 1a (the Service Layer adapter) and the maintainer's approval of the topology-feeds proposal. The API changes are reviewed before the code that uses them. The IS-IS direct feed also depends on sub-project 1b.

**Acceptance criteria.** The topology service and an agent in direct mode, fed the same capture, hold identical graphs including operator attributes. With two direct sources, losing one changes nothing; a link missing from one source's new snapshot is removed only if the other source also lacks it. With the platform stopped, a direct agent keeps answering and follows a link flap; operator attributes age out by their TTLs. With every direct source down past the hold-down, the agent switches to the platform feed and back. A `PollUpdates` request with another agent's epoch recomputes every listed path. The IS-IS direct feed passes the same tests in containerlab, and its graph matches the central IS-IS feed of the same lab. Service Layer types appear only in the adapters, the collector and the direct feed.

### 2. GUI

**Scope.** A web interface for operators: the topology by layer (IGP IPv4 and IPv6, composite), Flex-Algo topologies, link attributes with their provenance, live paths with their carriers and leases, and topology changes as they happen. Read-only in its first version.

**Depends on.** WP3 snapshot and change stream. Development can start against the replay collector and the committed datasets.

**Acceptance criteria.** Loads a snapshot and follows the change stream for srv6-labs-22 under replay; shows each layer and each Flex-Algo topology; shows a link flap from a replay scenario within one second of the change event; shows a path's nodes, links and SIDs for a TE scenario; never shows another tenant's paths. Built in its own repository under the same license and contribution rules.

### 3. Python SDK

**Scope.** A Python client for the Endpoint API, generated from the protos with a thin hand-written layer on top: session handling with Hello, Replay and reconnect, lease renewal, and the unary forms for endpoints that cannot hold a stream. Includes examples and notebooks that run against dev mode.

**Depends on.** The protos. Integration tests need WP6.

**Acceptance criteria.** Generated code comes from the tagged `api/` version and regenerates without manual edits; the session layer survives a server restart by replaying its installed paths; leases renew automatically and are released on exit; examples request a path in dev mode and print its carriers; unit tests run without a server; integration tests run in CI against the WP6 agent.

### 4. Telemetry and measured attributes

**Scope.** The telemetry pipeline from the HLD: Telegraf as the reference collector (gNMI input, NATS JetStream output), gnmic as the alternative, VictoriaMetrics for storage, and a writer that turns measured delay and utilization into operator attributes through the attribute API, with source, collection time, TTL and confidence. This is the input that auto-bandwidth will use.

**Depends on.** WP5 (attribute registry and operator API).

**Acceptance criteria.** Interface counters and measured delay from the XRd lab reach VictoriaMetrics; registered attributes for measured delay and utilization are updated on every link at a configurable interval; values carry provenance and expire by TTL, after which the computation library treats them as absent; a CEL intent template can filter on utilization; dashboards for the pipeline are committed under `deploy/`.

### 5. Enricher plugins

**Scope.** Out-of-process gRPC plugins that attach operator attributes from outside systems. First examples: country and sovereignty zone from an inventory system such as NetBox, carbon intensity per site from a public API, and a static cost table. The plugin interface and its trust handling (enrichers are untrusted) are part of the work.

**Depends on.** WP5. A short proposal defines the plugin interface before the first plugin.

**Acceptance criteria.** The plugin interface is defined in `api/` and reviewed; each plugin registers its attributes, writes values with provenance and handles its source being unavailable without stale values outliving their TTL; a TE scenario that filters on a plugin-supplied attribute gives the expected path; plugin failures cannot block topology updates.

### 6. XRd lab and nightly conformance

**Scope.** The 22-node srv6-labs topology as a containerlab definition with configurations, a self-hosted runner, and a nightly job that compares DDTE's computed paths with how the routers actually forward.

**Depends on.** WP2 TE scenarios. The full comparison needs WP6 and the XRd nightly workflow from WP0.

**Acceptance criteria.** Configurations are committed without credentials; the lab comes up from one command on the runner; the nightly runs only on schedule and manual dispatch against main, never on pull requests; for each TE scenario it confirms the routers forward along the expected path, using SRv6 Path Tracing where available and traceroute otherwise; results are published as a workflow artifact.

### 7. Southbound push

**Scope.** The operator-push half of the HLD, for IOS XR in v1.0 and SONiC in v1.2 (the first non-Cisco target, verified with SONiC-VS in containerlab). For IOS XR: a programmer plugin that installs SR policies with explicit segment lists and binding SIDs on IOS XR headends through the Service Layer API, applies desired state idempotently and reports the state actually programmed. PCEP and gNMI configuration are possible later targets. `sl_srte_policy.proto` shapes the design:

- Explicit candidate paths are built from the encoder's SID list, with the behavior and SID structure given per SID, because IOS XR packs uSIDs itself.
- Colors come from operator configuration, a mapping from path class to color; DDTE does not allocate them. Steering traffic into a policy stays in router or BGP configuration.
- Binding SIDs are dynamic only for now. The allocated value is learned from the SR policy data in the BGP-LS stream.
- Each headend has one owning programmer, because the router allows one session per client ID.
- The `operation_id` keeps increasing across failover, for example derived from the store's sequence.
- The programmer chooses PRESERVE or DELETE persistence per policy and handles the Start and End of replay.
- An optional lower-preference dynamic candidate path acts as a fallback if DDTE is unreachable.

The programmer may import `third_party/cisco-service-layer/`; its types do not leave the plugin.

**Depends on.** WP4, and the push API, which starts as a proposal and an `api/` change.

**Acceptance criteria.** The push API is reviewed and merged before the plugin; the plugin installs, updates make-before-break and removes a policy on an XRd headend; repeating the same desired state changes nothing; the reported state matches the router's; a restart rebuilds state from the router without disrupting installed policies. Service Layer protobuf files are used with the permission recorded in `NOTICE`.

### 8. Solvers

**Scope.** Further path computations behind the computation library's solver interface: disjoint pairs (Suurballe or Bhandari) with node, link and SRLG disjointness, k-shortest paths, and min-max utilization. Later, an out-of-process global optimizer behind the same interface.

**Depends on.** WP4 interfaces.

**Acceptance criteria.** Each solver has TE scenarios in the brief's style, with expectations from an independent oracle; disjointness is verified, not assumed; results are deterministic under the brief's tie-break rule; benchmarks on generated topologies are recorded; the encoder turns every solver result into carriers under the SRv6 encoding rules without solver-specific code.

### 9. Data-plane agents

**Scope.** Endpoint agents beyond the Linux reference, starting in v1.1: Cilium SRv6 or eBPF programs through cilium/ebpf, a Kubernetes DaemonSet, and later SONiC or SmartNIC agents. Each declares its real capabilities and programs only what it can.

**Depends on.** WP7 as the reference implementation, and the conformance suite (sub-project 10) once it exists.

**Acceptance criteria.** The agent declares capabilities that match what it can program, including supported uSID modes and decapsulation behaviors; it passes the conformance suite; it replays installed paths after a restart; traffic follows the computed path in a containerlab test with packet-capture assertions.

### 10. Agent conformance suite

**Scope.** A black-box test suite, scheduled for v1.1, that any endpoint implementation can run against a DDTE deployment: capabilities, replay, requests, leases, renewal, release, make-before-break replacement and withdrawal, and behavior across server restarts.

**Depends on.** WP6.

**Acceptance criteria.** The suite runs against the Linux reference agent in CI and passes; each test names the HLD or brief requirement it checks; a deliberately broken agent (for example one that skips replay or breaks before make) fails the matching test; third parties can run it from a published container image.

### 11. Scale and performance

**Scope.** Synthetic topologies of 1,000 to 10,000 nodes from the WP2 generator, and benchmarks for SPF and constrained SPF, CEL evaluation, snapshot load, change-stream throughput and agent fan-out of path updates. Also a direct-mode scale test (v1.0 or v1.1): 128, then 256, then 512 TE agents, each streaming topology from XRd route reflectors over the Service Layer API.

**Depends on.** The WP2 generator for topologies; WP4 for computation benchmarks; WP6 for fan-out.

**Acceptance criteria.** Generated scale datasets are reproducible from committed parameters; benchmarks run in CI on demand with results stored as artifacts; a regression beyond an agreed threshold fails the run; a short report records where time and memory go at each size. The direct-mode test records, at each agent count, the route reflectors' CPU and memory, time from a link change on the router to every agent's graph, and the time for all agents to finish their initial snapshot after a reflector restart.

### 12. Identity and security

**Scope.** Production identity for v1.0: mTLS between components with SPIFFE identities, OIDC for the operator API, the Envoy API gateway configuration, and tests that prove tenant isolation.

**Depends on.** WP5.

**Acceptance criteria.** Components refuse plaintext and unauthenticated connections outside dev mode; tenant comes only from the caller's identity; isolation tests show one tenant cannot see or affect another's paths, leases or attributes; credentials and certificates never appear in logs; the gateway configuration is committed and tested.

### 13. Deployment and observability

**Scope.** The two deployable units from the HLD: a `platform` Helm chart and an `agent-site` chart (also packaged as a container image or static binary with a systemd unit for sites without Kubernetes), an umbrella chart that installs both, OpenTelemetry tracing across the request path, and Grafana dashboards for the platform and agents.

**Depends on.** WP0 container images. Can be built in small pieces as components land.

**Acceptance criteria.** The v0.1 stack installs on a local Kubernetes cluster from the umbrella chart; a path request produces one trace across the API gateway, agent, computation and topology service; dashboards cover topology freshness, request latency, lease counts and errors.

### 14. Documentation site

**Scope.** A public documentation site: concepts (platform, apps, the Endpoint API, the SRv6 encoding rules), tutorials (run the replay lab, make a first path request, write an enricher), and API reference generated from the protos.

**Depends on.** The protos and the HLD.

**Acceptance criteria.** The site builds in CI from `docs/` and the protos; every tutorial runs as written against the current main branch and is tested in CI; the API reference regenerates on every API change; nothing in it comes from confidential material.

### 15. Inter-domain topology and egress steering

**Scope.** Extend DDTE's model beyond the SRv6 domain, so a request can name a destination anywhere: in another data center behind an eBGP fabric, in a partner network, or across the internet. DDTE computes explicit paths only where it has full topology and SRv6 control. Beyond that it chooses the exit and, where BGP data allows, the remote ingress, and says plainly which part of the path it does not control.

- **BGP unicast in the global table.** Ingest BMP `peer` and `unicast_prefix_v4/v6` messages (post-policy Adj-RIB-In and Loc-RIB where available) into the composite layers, keeping every advertisement with its path attributes, as the Jalapeno mapping note already requires. VPN prefixes stay out of scope here and follow as their own extension.
- **External domains as graph elements.** An AS-level layer: each external AS is a vertex, with edges from observed AS adjacencies in AS paths and from eBGP sessions. Where an external domain exports BMP itself, such as an eBGP-only data center fabric with an AS per switch, its sessions become links and its switches become nodes, so the fabric's real topology is in the graph even without an IGP.
- **Exit points.** Each pair of a border router and an external peer is an exit, with the prefixes it offers and, where the lab or network advertises them, SRv6 peer SIDs for steering to that exact peer. Without a peer SID, the exit is reached by the border router's uN and the router's own BGP decision.
- **Remote ingress selection.** For a destination with several possible ingress points into its domain, DDTE chooses the exit whose advertisements lead to the wanted ingress, using only what BGP carries (AS path, next hop, communities including large communities, MED) and measured performance per exit. It never claims control beyond the exit. Where the remote domain is SRv6 and cooperates, for example another DDTE deployment or a customer's own backbone, the path can carry the remote ingress router's SID across the boundary.
- **Paths with segments of different control.** A path result describes each segment as explicit (SRv6 under DDTE control), steered (DDTE chose the exit or ingress) or routed (BGP decides). Metrics beyond the exit are absent unless measured, following the presence rules.
- **Measured exits.** Per-exit latency and loss toward destination prefixes, from active probes or SRv6 Path Tracing, written as attributes with provenance (sub-project 4), so a profile can ask for the lowest-latency exit to a destination. Published work on edge egress steering is prior art here: Google's Espresso and Meta's Edge Fabric (both SIGCOMM 2017).

**Scale.** A full internet table is about a million IPv4 and a few hundred thousand IPv6 prefixes, received from several peers. Prefixes are not graph vertices at that scale: advertisements live in plain tables, the graph stays at node, exit and AS level, and agents resolve destinations with an in-memory longest-prefix-match table. Import can be limited by policy to prefixes of interest.

**Depends on.** WP3 (BGP advertisements kept as the mapping note requires); WP4 (graph layers and encoder); sub-project 4 for measured exits; sub-project 6 for the lab. The design starts as a proposal in `docs/proposals/` and updates the HLD's scope and data model sections, then an `api/` change for the AS-level layer, exits, path segments with their control class, and destinations outside the domain.

**Acceptance criteria.**

- The proposal and HLD update are reviewed and merged, then the API change, before any code that uses them.
- A lab extends srv6-labs-22 with an eBGP data center fabric that exports BMP (FRR or SONiC, an AS per switch), two transit ASes standing in for the internet, and a remote site reachable through two ingress routers. SRv6 peer SIDs are advertised on at least one border router.
- The graph contains the external fabric's switches and sessions, the AS-level layer and every exit, and matches a manifest of expected counts.
- For a destination at the remote site, requests return: an explicit SRv6 segment to the chosen border router and peer, using the peer SID where one exists; the remaining segments marked steered or routed; and metrics only where they are known or measured.
- Packet capture shows traffic arriving at the intended remote ingress for each of: an operator-pinned ingress, lowest measured latency, and avoiding an AS or a country (from AS path and operator attributes). When BGP gives no way to reach the requested ingress, the request fails with a clear reason instead of silently using another.
- A synthetic BMP feed the size of a full IPv4 and IPv6 table, from several peers, is ingested at a recorded rate and memory cost, and the topology service keeps serving snapshots and changes while it loads.

### 16. Later apps and platform services

**Scope.** Work the HLD places in v1.0, v1.1 and v2: the reservation ledger and group coordinator (v1.0); read-only MCP access and the analytics app, with the persistent topology view and what-if analysis (v1.1, or later if those releases are already large); the allocation service for data-center fabrics and the MRC app, with its central service and per-NIC agents (v2). DDTE allocates nothing in the WAN in v1.

**Depends on.** The v1.0 platform. These are likely to stay with the core team; contributors can help with proposals, tests and labs.

**Acceptance criteria.** Defined per service in the v1.0, v1.1 and v2 briefs.
