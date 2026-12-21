# DDTE high-level design

Dec 12, 2026 · @Bruce McDougall · Draft 0.1

## Purpose and goals

DDTE is an open-source SDN control system that gives any endpoint (a router headend, a host, a pod, a CPE, an application) SRv6 instructions computed against a live, multi-layer model of the network. It is a hybrid of decentralized and centralized SDN, closer to BGP route reflection than to either extreme: not every router computing for itself, as in Google's dSDN, and not one controller computing for the whole network, but a central platform for infrastructure services and data processing (collection, the topology record, identity and policy, reservations) and distributed app agents (WAN TE, MRC, and future apps) that make real-time and near-real-time decisions close to the endpoints they serve. Decoupling the two is expected to bring the scale and responsiveness that motivate dSDN and the extensibility that motivated [Jalapeno](https://github.com/cisco-open/jalapeno): new apps, data sources and attributes plug into a shared data platform without changing its core. 

DDTE can interact with endpoints in either a pull or push model. In the pull model, which follows "Google Maps", the endpoint states what it needs, DDTE answers with forwarding instructions, and the endpoint programs its own forwarding. In the push model, DDTE programs the endpoint directly. DDTE is intended as the open reference and ecosystem layer for SRv6 decentralized SDN, hosted under [github.com/segmentrouting](https://github.com/segmentrouting).

**Goals**

- **Use-case agnostic.** WAN traffic engineering is the first app. MRC, service chaining, VPC augmentation and others arrive as separate apps on shared infrastructure.
- **Endpoint agnostic.** Any endpoint can consume DDTE's SDN services: routers, switches, TE headends, hosts, VMs, CNIs, pods, SmartNICs and DPUs, CPEs, SD-WAN edges, and cloud or Kubernetes gateways.
- **Pull and push.** Endpoints request instructions and program them themselves (pull). DDTE can also program endpoints directly (push), driven by operator intent.
- **Extensible constraints.** Operators add attributes such as sovereignty, carbon, cost or secure path to nodes and links without changing code.
- **SRv6-first, transport-extensible.** Paths are computed as abstract paths and rendered by encoders; SRv6 uSID is the first encoder.
- **Secure by design.** Every request is authenticated and authorized, and every issued instruction is enforceable in the data plane.
- **Production grade.** High availability, horizontal scale to millions of endpoints, and full observability are design requirements, not later features.
- **Easy to contribute to.** A developer runs the stack and a small lab topology on one machine with Docker and containerlab, behind stable, versioned APIs. Production deployments run on Kubernetes (see Deployment and packaging).

**Non-goals**

- A graphical UI. The APIs are designed so community projects can build one.
- Replacing the IGP or BGP where they run. In WAN and front-end data-center networks, natural routing stays the default for most traffic. AI backend fabrics running MRC may have no routing protocols at all; there, DDTE supplies the paths over static, topology-derived forwarding, and where no topology feed exists either, an operator supplies the topology as a file (see Data collection).
- Making per-packet or per-flow forwarding decisions. DDTE hands endpoints paths or sets of paths, and the endpoint chooses which packet or flow uses which: for example, headend routers performing PBR-into-SRv6-policy, MRC spraying packets across its EV set, or a Cilium policy steering a matched flow onto an SRv6 path.
- Depending on proprietary vendor features. DDTE consumes them as optional inputs where they are exposed.
- Reproducing earlier prototypes. [Jalapeno](https://github.com/cisco-open/jalapeno) and [syd](https://github.com/jalapeno/syd) inform the design but do not constrain it. Reuse their ideas, such as Jalapeno's mapping of BGP AFI/SAFI data into the graph and syd's programming-ready response fields, not their code structure. syd's pinning of flows to paths predates MRC and does not apply to it.

## OPEN and DDTE

This project is the open-source implementation of DDTE within the OPEN framework. Both are described in Internet-Drafts published in December 2026; they are individual submissions, with no IETF standing yet.

- **OPEN** ([draft-clad-srv6ops-open](https://datatracker.ietf.org/doc/draft-clad-srv6ops-open/)), Observe, Plan, and Engineer SRv6 Networks, is a framework of three functions. *Observe* uses data-plane counters and probes: every node counts traffic toward each locator prefix, every headend counts traffic per segment list, and STAMP measures delay, loss and liveness per ECMP path. *Plan* runs capacity planning and planned maintenance as what-if analysis on the demand matrix, which the Deterministic Demand Matrix draft ([draft-williams-srv6ops-srv6-ddm](https://datatracker.ietf.org/doc/draft-williams-srv6ops-srv6-ddm/)) computes from those counters. *Engineer* keeps most traffic on IGP shortest paths, uses Flex-Algo and SR Policies for specific requirements, handles congestion with tactical TE and auto-bandwidth ([draft-venkateswaran-spring-srv6-autobw](https://datatracker.ietf.org/doc/draft-venkateswaran-spring-srv6-autobw/)), and computes SR Policy paths with decentralized TE agents.
- **DDTE** ([draft-sidor-spring-ddte](https://datatracker.ietf.org/doc/draft-sidor-spring-ddte/)), a Decentralized Disaggregated architecture for SRv6 Traffic Engineering, is that TE architecture. Headends (routers or hosts) request paths from a TE agent over PCEP or an API, and install the segment lists and weights it returns. A TE agent serves a set of headends like a route reflector, learns topology from BGP-LS, and keeps no persistent state. A bandwidth registry keeps the ledger of reservations per link and per priority and admits each one atomically across every link of its segment lists, without knowing segment lists or intents. A group registry designates one TE agent per association group, so related SR Policies from different headends are computed together. Transit nodes keep no per-path state. The comparison with RSVP-TE over SR is in [draft-venkateswaran-spring-comparison-ddte-rsvp](https://datatracker.ietf.org/doc/draft-venkateswaran-spring-comparison-ddte-rsvp/).

| Draft term | In this document | Stage |
| --- | --- | --- |
| Observe | Collectors, topology service, telemetry pipeline | v0.1, v1.0 |
| Plan | Analytics app: demand matrix, what-if (counters collected from v1.0) | v2 |
| TE agent | WAN TE agent | v0.1 |
| Intent template | Constraint profile | v0.1 |
| Bandwidth registry | Reservation ledger | v1.0 |
| Group registry, association group, designated TE agent | Group coordinator, group, the agent it assigns | v1.0 |
| Headend | Endpoint: a router headend, or a host running an agent | v0.1 (hosts), v1.0 (routers) |

Beyond the drafts, this project adds a central platform (a multi-source topology record, operator attributes with CEL constraints, identity and trust tiers), the pull model with leases for hosts and other endpoints, and later MRC. The planned rename of the project and codebase to DDTE also moves this document and the code to the drafts' terms.

## Design principles

These eleven principles guide component decisions. They are defaults, not absolutes: an app may depart from one when its use case requires it, and its design says so. When two principles conflict, the earlier one wins.

1. **Secure by design.** No endpoint receives an instruction it is not authorized for. When an endpoint outside the operator's control writes its own carriers, every instruction issued to it can be checked at the first operator-controlled hop by a small, shape-based rule. For headends and operator-managed endpoints, data-plane checks are optional defense in depth.
2. **Natural routing first, where routing runs.** In WAN and front-end data-center networks, most traffic follows IGP or BGP shortest paths and ECMP, broad intents use Flex-Algo, and explicit paths are issued only where a requirement needs them; bandwidth awareness is the exception. Apps for fabrics without routing protocols, such as MRC, issue explicit paths by design.
3. **Separate collection, state, computation and programming.** Data collection, topology storage, path computation and device programming are independent components joined by versioned schemas, so each evolves and scales on its own.
4. **Apps on a shared platform.** Each use case is an app with its own engine. Apps share the platform's identity, reservation and allocation services and its topology record, and never each other's internals.
5. **Central topology baseline, app-level collection where needed.** Every deployment collects topology centrally, from any vendor, into one shared record. An app may also collect topology itself, straight from the network, when it must keep working without the platform, needs to see changes sooner, or benefits from computing TE in a distributed way, provided it produces the same model with the same keys.
6. **Stateless agents, recoverable state.** Computation agents keep no persistent state. On restart they rebuild from the topology feed plus state replayed by their clients. The only durable shared state is small: reservations, group assignments, allocations and policy. MRC follows the same pattern: NIC agents replay the carrier sets they have installed, and tenant slice and carrier-set allocations live in the allocation service.
7. **Distributed where scale or responsiveness requires it.** WAN TE agents run regionally and close to their clients, in the style of BGP route reflectors, with no single computation bottleneck. MRC splits the same way at a finer grain: a central MRC service coordinates workloads at placement time, and an agent on every host or NIC computes that NIC's entropy-value set and programs its forwarding, SRv6 encapsulation and packet spraying.
8. **Paths are abstract; encodings are pluggable.** Solvers produce paths over the graph. Encoders render them as SRv6 uSID carriers today and other transports later.
9. **Extensible without forking.** New attributes, constraints, data sources and southbound targets are added through registered schemas, expressions and plugins.
10. **API-first and versioned.** Every interaction crosses a typed, versioned gRPC API. Schemas are the contract with contributors.
11. **Vendor-neutral.** Multi-vendor support is designed in from the start. Vendor-specific capabilities are optional inputs that improve results when present and degrade gracefully when absent.

## Scope and phasing

DDTE ships in six stages, starting with a lab milestone (v0.1) that proves the pull model end to end on open-source routers. The phasing is a proposal; dates are set once the core team is staffed.

| Stage | Apps and use cases | Southbound | Platform | Exit criterion |
| --- | --- | --- | --- | --- |
| v0.1 lab MVP | WAN TE: single-destination requests, constraint profiles with one operator-defined attribute | Linux seg6 agent | Topology from BGP-LS through GoBMP (the IOS XR Service Layer feed follows in v1.0), BGP-LS dataset and replay collector, graph store, bus, dev-mode auth | In containerlab, a Linux host requests a low-latency path that honors a custom attribute, programs seg6, and packet capture on the lab nodes confirms the path |
| v1.0 | WAN TE: path diversity, guaranteed bandwidth, group requests, binding-SID delivery for untrusted endpoints | IOS-XR headends | Identity and policy, reservation ledger, group coordinator, HA, operator API, IOS XR Service Layer topology feed (central and direct mode) | Production-ready WAN TE for IOS-XR headends |
| v1.1 | WAN TE for operator-managed hosts | eBPF/Cilium agent | Read-only MCP, agent conformance suite | WAN TE for operator-managed hosts, and third-party agents verified by the conformance suite |
| v1.2 | WAN TE pushing paths to a non-Cisco device | SONiC first | A southbound programmer for SONiC | WAN TE programs SRv6 paths on SONiC switches, verified in containerlab with SONiC-VS |
| v2 | MRC app; analytics app (persistent topology view, path analytics, what-if); auto-bandwidth; tactical optimization | MRC on AMD RDMA NICs (possibly NVIDIA ConnectX); fabric ACLs on SONiC; PCEP and BGP SR-policy gateway | Allocation service with DC fabric plans, fabric policy emitter, ISE and SGT integration | Multi-tenant AI fabric with tenant-managed hosts enforced in the fabric |
| Later | Service chains with SGTs, VPC and Isovalent Private Networks augmentation, federation, metering | Additional vendors, DPUs, VPP | Digital twin, additional transports | Driven by contributors and design partners |

## Architecture overview

DDTE is layered: collectors feed a shared platform, apps compute on top of it, and endpoints and operators reach the apps through two gateways. The platform is central: it collects and records topology, merges operator attributes and telemetry, and runs the shared services. The first apps, WAN TE and MRC, are distributed: their agents compute close to the endpoints they serve, each from its own in-memory copy of the topology, fed by the platform or, in direct mode, straight from the network. The platform supports centralized apps as well, such as analytics.

![DDTE architecture: a central platform and distributed app agents](./images/ddte-architecture.svg)

Requests flow down from endpoints through the gateways to regional app agents. Topology flows up from the network through collectors and the bus, and, for agents in direct mode, straight from the network to the agent (see Data collection). Southbound programmers apply what apps decide and report back what is actually programmed.

## Topology and data model

The network is modeled as many graphs, not one. The platform's graph store holds every layer as the system of record. Each app agent keeps the in-memory topologies it needs, built from the platform's snapshot and versioned changes or, in direct mode, from its own feed with the same model and keys.

**Layers and subgraphs.** Following Jalapeno, a physical network is represented as several graphs: link layer, IGP per address family, SRv6 locators and SIDs, Flex-Algo, BGP peering and reachability for every AFI/SAFI, VPN and VRF subgraphs, and overlays. Endpoints attach at the edge of the graph, as attachment vertices on their ToR, PE or gateway, rather than as full graph nodes. This keeps the graph sized to the network, not to the endpoint count. Layers belong to the normalized model, not to the central store: any component holds the layers its sources provide. BGP-LS, collected centrally or in direct mode, provides the IGP per address family, SRv6 locators and SIDs, Flex-Algo and EPE peering, which is what WAN TE computes on. BMP adds BGP reachability and the VPN and VRF subgraphs. Operator topology files, overlays, attributes and telemetry arrive only through the platform. An agent in direct mode takes its own layers from the network and any others it needs from the platform; layers from the platform go stale by the same TTL rules as attributes if the platform is unreachable. The central graph store holds every layer.

**Portal edges.** A hop from one topology or domain to another is an edge that carries a reference (topology ID, vertex ID). The app that owns the target topology, or the graph store, resolves it. Federation between DDTE instances (a later release) reuses the same mechanism: instances exchange abstract reachability and path offers across portal edges, never their full topology, and authenticate each other with mTLS. An example is an end-to-end TE path across several service providers, or from a service provider's network into a public cloud. An agent in direct mode normally holds its own domain; portal edges come from central data (BGP, EPE, operator configuration), and the owner of the target (another app, the platform or a federated DDTE instance) resolves them. Paths within a domain therefore survive a platform outage, while paths across domains need the platform or the peer instance to be reachable.

**Attributes.** Every vertex and edge carries typed attributes declared in an attribute registry. Built-in attributes cover IGP and TE metrics, delay, bandwidth, utilization, SRLG, affinity and maximum SID depth. Operators register their own, such as sovereignty zone, carbon intensity, cost per Gb or encryption type, and populate them through the operator API, collectors or enrichers.

**Provenance and freshness.** Each attribute value records its source, collection time, TTL and confidence. The registry sets a freshness policy per attribute: stale compliance attributes (sovereignty, secure path) fail closed, and stale optimization attributes (carbon, cost) fail open. Enrichers that pull from external APIs or MCP servers are untrusted inputs, tagged with their provenance.

**Versioning.** Every change carries a monotonic sequence number per topology, and snapshots are tagged with the sequence they include. Agents that apply the same snapshot and changes hold the same graph, and every response is stamped with the topology version it was computed against. An agent in direct mode keeps its own sequence, so its versions also carry a topology epoch that changes when the agent restarts or switches feed; element keys are the same everywhere, because they come from protocol identifiers, so anything shared between agents, such as reservations, is keyed by element, never by sequence.

**Persistent topology view.** The analytics app keeps a view that adds new elements immediately and removes failed elements only after a hold-down period. What-if analysis and capacity planning use it, so a transient failure does not erase part of the network from planning.

**Graph store.** Postgres with [Apache AGE](https://news.apache.org/foundation/entry/asf-project-spotlight-apache-age) (openCypher and SQL, Apache 2.0, ASF governance) is the default. The same database holds reservations, allocations, policy and the audit log, which keeps the number of stateful components small. A storage interface allows other adapters, such as ArcadeDB. The graph store is never on the request path: apps compute in memory. ArangoDB is excluded because its source moved to the [Business Source License](https://www.github.com/arangodb/arangodb/blob/devel/LICENSE) from version 3.12.

## Data collection and the message bus

Topology is collected centrally in every deployment, and apps may also collect it themselves. Both produce the same normalized model with the same keys, so nothing downstream depends on which way topology arrived.

**Central collection, always.** Collectors feed the platform: they publish to a NATS JetStream bus, and the topology service normalizes, stores and serves snapshots and changes. Every deployment runs at least one central topology feed, from any vendor: GoBMP (BMP; the v0.1 feed, and the source for BGP unicast and peers), the Service Layer collector for IOS XR, or later the IS-IS link-state database through gnmic. Central collection is the platform's record of the network even when every agent runs in direct mode: operator attributes attach to its elements, the reservation ledger and analytics use it, the GUI shows it, and agents fall back to it. It is also the practical home for full BGP tables, which may be too heavy to send to every agent. For high availability, routers send BMP to more than one GoBMP instance, deployed as a stateful set across a multi-node Kubernetes cluster; the topology service applies a repeated message as a no-op, so duplicate feeds are harmless.

**Direct mode, optional per app.** An app's agent can also take topology straight from the network, normalize it in process with the same adapter code the topology service uses, and build its in-memory graph from it. It keeps fresh topology when the platform, bus or database is unavailable, and sees changes one hop from the network, following the fate-sharing argument of Google's decentralized SDN work (see Prior art). Operator attributes still come from the platform's attribute stream, and the agent falls back to the platform feed when every direct source is down. Agents in direct mode do not use the bus. In v1.0, WAN TE runs in direct mode on IOS XR through the Service Layer API's `SLBgplsTopo.SLBgplsTopoNotifStream` subscription (`sl_bgpls_topology.proto`), which streams BGP-LS topology from two or more route reflectors or SR-PCEs as decoded protobuf messages. Later versions add direct feeds for other vendors, such as the IS-IS link-state database over gNMI, with gnmic running beside the agent.

Each component that holds topology from several sources tracks which elements each source has sent. An element exists while at least one source holds it; the start and end of a source's snapshot (the Service Layer stream's Start and End markers, or a gNMI subscription's initial sync) mark and sweep that source's elements; and a lost source keeps its elements for a hold-down. When sources disagree about an element's attributes, sources of different kinds follow a configurable priority order, by default the Service Layer feed, then BGP-LS through GoBMP, then the IS-IS link-state database, then an operator topology file; between sources of the same kind, such as two route reflectors, the most recent update wins, with configuration order breaking ties, and every disagreement is counted as a metric. A lost source keeps its elements for a hold-down of 30 seconds by default, configurable per kind of source. Direct mode gives agents read-only, TLS-protected connections to routers, and each agent in direct mode is one more topology subscriber on each router it uses, so the routers' limits cap how many agents use it. Route reflectors serve thousands of BGP clients, so direct mode is expected to support hundreds of agents; a scale test with 128, 256 and 512 agents confirms it (v1.0 or v1.1). The design is in `docs/proposals/topology-feeds.md`.

![DDTE data collection: central collection and direct mode](./images/ddte-data-collection.svg)

**Collectors.** A collector is a program separate from the topology service, deployed in its own container, that speaks one source protocol. Off-the-shelf collectors publish in their own formats: GoBMP publishes BMP-derived JSON, gnmic publishes gNMI updates, and Telegraf publishes telemetry. DDTE writes its own collector only where no off-the-shelf one exists: `cmd/ddte-collector-slapi` subscribes to the Service Layer BGP-LS stream for central collection and publishes the messages, with the stream's Start and End markers, to the bus. The topology service normalizes each source in a per-source adapter, and every adapter produces the same model with the same keys. DDTE contains no gNMI client code; gnmic does the subscribing for gNMI sources, centrally or beside an agent. Each vendor needs its own mapping from its native model to DDTE's: IOS-XR is implemented first, and the repository documents how to add Arista, Juniper and others. Telemetry follows the same pattern: Telegraf publishes in its own formats, a small normalizer republishes the signals apps act on (utilization, delay) as DDTE protobuf, and raw metrics flow to the bulk store.

**Central topology collection**

| Source | Protocol | Stage | Notes |
| --- | --- | --- | --- |
| BGP (all AFI/SAFI) and BGP-LS | BMP via GoBMP | v0.1 | Reuses Jalapeno's mapping of AFI/SAFI data into the graph. The source for BGP unicast and peers in every release |
| BGP-LS topology (IOS XR) | Service Layer API, `SLBgplsTopo.SLBgplsTopoNotifStream` | v1.0 (WP3b) | `cmd/ddte-collector-slapi` publishes to NATS; an SL-API adapter in the topology service normalizes it |
| IGP topology (any vendor) | IS-IS link-state database over gNMI, through gnmic | Roadmap | Subscribes to one or two Level 1-2 routers per area |
| Operator-supplied topology | A YAML or JSON topology file through the operator API | v1.1 | For networks with no routing protocols or topology feeds, such as some AI backend fabrics, and for labs. Each upload is a full snapshot of that source, marked and swept like any other source, and normalized into the same model and keys; the format follows the dataset generator's topology input |

**App topology collection (direct mode)**

| App | Source | Protocol | Stage | Notes |
| --- | --- | --- | --- | --- |
| WAN TE | BGP-LS topology (IOS XR) | Service Layer API, `SLBgplsTopo.SLBgplsTopoNotifStream` | v1.0 | Each agent subscribes to two or more route reflectors or SR-PCEs and embeds the SL-API adapter |
| WAN TE | IGP topology (any vendor) | IS-IS link-state database over gNMI, through gnmic beside the agent | Roadmap | Same adapter as the central IS-IS feed |

**Other data collection**

| Source | Protocol | Stage | Notes |
| --- | --- | --- | --- |
| Link and interface telemetry | gNMI streaming | v1.0 | Utilization, errors, measured delay; reference collector is Telegraf (gNMI input, NATS JetStream output), with gnmic as a gNMI-specific alternative |
| Traffic demand | IPFIX; vendor demand counters where available | v1.0 | Vendor counters are optional inputs. On IOS XR, per-locator forwarding counters per outgoing interface come from `Cisco-IOS-XR-fib-common-oper:cef-accounting` (`srv6locs`); with counters from every router, the Deterministic Demand Matrix method ([draft-williams-srv6ops-srv6-ddm](https://datatracker.ietf.org/doc/draft-williams-srv6ops-srv6-ddm/)) yields a demand matrix. See `docs/notes/srv6-traffic-accounting.md` |
| Path verification | SRv6 Path Tracing | v1.0 | Correlated by path ID |
| Host telemetry | Cilium Hubble, DDTE agents, SmartNIC statistics | v1.1 | Endpoints act as sensors as well as consumers |
| External attributes | REST APIs, MCP servers | v1.0 | Untrusted enrichers with provenance |
| Identity context | SPIFFE, Cisco ISE (pxGrid) | v1.0 and v2 | Feeds the identity and policy service |

**Real-time and bulk paths.** The real-time path carries topology changes, path-class invalidations and reservation events, and holds only current state. The bulk path carries time-series telemetry, flow records and history into a separate analytics store behind a storage interface, so other stores such as InfluxDB can be added. In v1.0 that is VictoriaMetrics (Apache 2.0), single-node by default with its cluster mode for scale, holding link and interface metrics, measured delay and aggregated traffic demand, with long-term retention. ClickHouse (Apache 2.0) joins in v2 with the analytics app, for raw flow records and path history. Keeping history out of the real-time path is what keeps real-time state small.

**Bus.** NATS JetStream is the default: a single binary, subject wildcards that suit per-topology and per-path-class fan-out, request-reply, and leaf nodes for edge sites. NATS remains [Apache 2.0 under the CNCF](https://www.cncf.io/announcements/2025/05/01/cncf-and-synadia-align-on-securing-the-future-of-the-nats-io-project/), and GoBMP publishes to NATS natively ([GoBMP README](https://github.com/sbezverk/gobmp/blob/master/README.md)). Kafka may be added later as a second transport. In particular, the topology service and telemetry collectors should be able to consume from an operator's own Kafka topics (for example, GoBMP's Kafka output) in addition to NATS subjects, since many operators already run Kafka. Redpanda is excluded because of its source-available license.

**Schemas.** Message and API schemas are protobuf, kept in `api/`, with versioned packages (`v1alpha1`, then `v1`) and breaking-change checks in CI. A published compatibility policy tells collector authors which changes they must absorb.

**Export.** DDTE emits OpenTelemetry metrics, logs and events. Splunk, Prometheus, Grafana and Elastic are exporters behind an OpenTelemetry Collector or a Kafka Connect sink, so no single analytics product shapes the core.

## Platform services

Six platform services sit between collection and the apps. All of their durable state lives in the platform's Postgres database, and none of them is on the per-request computation path except identity checks and reservations.

| Service | Responsibility | Durable state | Stage |
| --- | --- | --- | --- |
| Topology service | The central topology record and feed: consumes collector messages, writes the graph store, publishes versioned changes and the attribute stream, serves snapshots. Apps compute on their own in-memory graphs, fed by this service or directly from the network | Graph layers, attribute registry | v0.1 |
| Identity and policy | Authenticates callers through identity-provider plugins; maps each identity to a tenant, trust tier, group (SGT) and the constraint profiles it may use; denies out-of-policy requests | Tenants, bindings, operator policy, audit log | v0.1 (dev mode), v1.0 |
| Reservation ledger | Tracks reservable bandwidth per link and grants reservations atomically across every link of a path | Reservations, priorities | v1.0 |
| Group coordinator | Designates one agent per group of related requests from different clients, so disjoint or co-routed paths are computed together; the first agent to ask is designated if none is, and other agents relay requests to it | Group assignments | v1.0 |
| Allocation service | Allocates the identifiers DDTE owns, under per-domain allocation plans: in v2, tenant slices and carrier sets in data-center fabrics | Allocation plans and allocations | v2 |
| Fabric policy emitter | Generates data-plane enforcement rules from allocations and trust tiers and hands them to southbound programmers | Emitted rule sets and their versions | v2 |


**Reservation ledger.** A reservation either succeeds on every link of the path or fails on all of them, in one database transaction, so there are no partial reservations to roll back. Priorities allow preemption, with notice to the affected holders. A reservation can be resized atomically on every link of its path, and a make-before-break move does not charge links shared by the old and new paths twice. Following the DDTE draft, the ledger works on links and amounts: a request lists the bandwidth per link and priority (0 highest, 7 lowest), and the ledger never sees segment lists, weights or intents. A refusal names the links that lack capacity and their available bandwidth, so the agent can recompute, and available bandwidth per link and priority is pushed to agents by subscription. A reservation belongs to the headend's SR Policy, not to the agent that made it: when a headend moves to another agent and replays its paths, the new agent keeps the still-valid paths and their reservations. Reservations are released when the headend does not return within a configurable time; losing the connection between an agent and the ledger releases nothing. For router headends a reservation is per SR Policy; for many hosts in one path class, the agent may hold one reservation for the class.

Three design requirements apply to the v1.0 ledger:

- **Scheduled reservations.** A reservation has a start time and an optional end time, so an orchestrator (Slurm, Kubernetes) can book bandwidth ahead for an AI job that knows when and how much it will send between sites. The schema carries time from the first version, even if v1.0 admits only immediate reservations.
- **Admit-only requests.** Besides reservations an agent computes, a host may select its own paths and reserve their bandwidth directly at the ledger, as the DDTE draft's second host mode describes; both kinds are accounted in the same ledger.
- **Partitioning.** One ledger instance can serve the network, or instances can be partitioned by region, with a cross-region reservation granted by every instance involved or by none. Each instance replicates synchronously to a standby.

**Allocation plans.** A plan describes how one domain's identifier space is structured. A data-center fabric plan can use structured, class-based identifier ranges and power-of-two-aligned slices, because Clos fabrics are symmetric. WANs differ: locators, functions, uA SIDs and Flex-Algo instances are provisioned on the routers by the operator's provisioning system, and DDTE learns them from the topology. DDTE allocates nothing in the WAN in v1. Overlaying a WAN with a new uSID block that DDTE allocates is out of scope for v1; later use cases such as service chains may need DDTE-owned service SIDs. The plan format is still open (see Open questions).

**Fabric policy emitter.** Where an endpoint that writes its own carriers is outside the network owner's control, each carrier layout an app can issue to it has a matching enforcement rule. The emitter turns allocations into those rules (ingress shape checks and egress checks for fabrics, binding-SID and filter configuration for PEs and gateways) and versions them alongside the allocations that produced them. Single-tenant deployments and operator-managed endpoints need no emitted rules, though an operator can enable them as defense in depth.

## Apps and path computation

Each use case is an app: a fleet of stateless agents running its own engine on a shared contract and a shared computation library. Apps live in their own repositories and release on their own cadence.

**App contract.** An app consumes topology snapshots and changes through the platform SDK, or, in direct mode, from the network through embedded adapters, with operator attributes from the platform; calls the identity, reservation, group and allocation services; exposes its services through the API gateways using the shared common types; and emits OpenTelemetry. It never reads another app's state directly. 

**Agents.** An agent holds client sessions and computes, close to its clients, in the style of a BGP route reflector. Each client is configured with an ordered list of agents (primary, then backups). Agents cache results per path class, so many endpoints with the same attachment point, destination and constraint profile share one computation. Session handling and computation can be split into separate tiers later if measurements call for it.

**Weighted segment lists.** A bandwidth-reserved path is strict, so the links it uses are known exactly. When one path lacks the capacity, the agent returns several segment lists for one request, with weights proportional to the bandwidth each carries, and derives the per-link reservation from them (v1.0). The endpoint spreads traffic by weight.

**Colors and intent templates.** A router headend asks for an SR Policy by color. The agent maps the color to a constraint profile (the DDTE draft's intent template) through operator configuration, and a request may override the profile's parameters, such as bandwidth, priority and group. Profiles are defined centrally, so every agent applies the same one for a color.

| App | What it does | Stage |
| --- | --- | --- |
| WAN TE | Placement (include and avoid, latency bounds, operator attributes), path diversity, guaranteed bandwidth, binding-SID delivery to untrusted endpoints (headends and managed endpoints receive explicit paths); later auto-bandwidth and tactical optimization | v0.1 to v2 |
| MRC | A central MRC service coordinates workloads when they are placed or their membership or the topology changes; an agent on each host or NIC computes that NIC's entropy-value set as SRv6 carriers and programs it | v2 |
| Analytics | Path and topology analytics, the persistent topology view, what-if analysis | v2 |
| Service chain, VPC | Chains of SRv6-aware services with SGTs; path services for VPC-like overlays such as Isovalent Private Networks | Later |

**MRC timescales.** The MRC app works at placement time. Spraying across the carrier set, congestion response and path health stay in the transport, at microsecond timescales. The MRC app never pins flows to paths. Path pinning remains appropriate for other use cases, including front-end data-center TE.

**Congestion response target.** WAN TE reroutes the highest-priority traffic within 60 seconds of a congestion event, with 15-second telemetry collection and three consecutive samples over threshold before acting. Detection uses 45 seconds of that budget, so telemetry pipeline delay, computation, reservation, the push to the headend and make-before-break programming must fit in about 15 seconds. WAN TE triggers on congested links rather than per-policy averages, reroutes in priority order, and protects the control plane with per-policy hold-downs, a cap on changes per cycle and hysteresis. Collection interval and sample count are tunable per deployment.

**Auto-bandwidth.** Auto-bandwidth follows the SRv6 auto-bandwidth draft: the headend measures each SR Policy's traffic as the sum of its segment-list counters, and at the end of each adjustment interval (or early, on overflow or underflow) asks its agent for a new bandwidth within its minimum and maximum. The agent recomputes the segment lists and weights, reserves the change in the ledger, and returns them; if no more bandwidth is available, the current paths stay. Router headends run this natively where supported. For hosts, the Linux agent implements the headend side in v2. It needs per-segment-list traffic counters, which plain seg6 routes do not provide, so the agent adds them with eBPF or nftables in v1.1, where they also feed Observe. Policies driven by job orchestration can reserve ahead instead (see Reservation ledger).

**Computation library.** Shared code in the platform's public packages:

- **Graph.** An in-memory multi-topology graph with portal edges, built from snapshot plus changes.
- **Constraint engine.** Constraint profiles are named, operator-defined expressions in [CEL](https://github.com/google/cel-go) over registered attributes, replacing fixed constraint fields. When a Flex-Algo already satisfies a profile, the engine uses it instead of an explicit path (natural routing first).
- **Solvers.** A Go interface with built-in shortest-path and constrained shortest-path, k-shortest paths, and disjoint pairs (link, node, SRLG) that report the diversity level actually achieved. Heavy global optimizers, such as ILP for auto-bandwidth, run out of process and in batch, never on the request path.
- **Encoders.** The SRv6 uSID encoder produces the shortest segment list that enforces the path on top of IGP or Flex-Algo shortest paths, in uA or uN mode, using one carrier where possible. It respects the endpoint's declared maximum SID depth and returns `CAPABILITY_INSUFFICIENT` rather than truncating. Every carrier it emits matches a layout the fabric policy emitter can enforce.

## Endpoint interaction model

An endpoint holds a long-lived session with a regional agent, receives leased instructions with a precomputed backup, and replays what it has programmed whenever it reconnects. The model works the way a navigation app does: detection is local, the server is asked for a new route when needed, and the route is refreshed periodically.

**Session lifecycle**

1. **Connect.** The endpoint opens an mTLS session to the first reachable agent in its ordered list and presents its identity.
2. **Declare capabilities, once.** Maximum SID depth, supported encapsulations (single carrier only, reduced encapsulation, full SRH), uSID format and mode (uA or uN), programming target, and probe support. Requests never repeat these.
3. **Replay.** The endpoint sends the instructions and leases it has programmed, with their path IDs. The agent keeps those still valid, reconfirms their reservations, and recomputes only the rest. This is how agents rebuild state after a restart or failover without synchronizing with each other.
4. **Request.** A single-destination request or a group request (below).
5. **Receive.** Instructions, a lease, a disjoint backup and metadata.
6. **Renew.** Jittered lease renewals double as liveness checks and demand reports.
7. **Update.** The agent pushes replacement instructions on the session when a path becomes invalid or a better one is available.
8. **Complete.** The endpoint releases its leases, with an optional graceful drain; every release carries a reason code.

If a session drops, the agent marks its state stale and starts a cleanup timer; reservations are released only when the timer expires. If an endpoint can reach no agent for a long period, a state timeout applies: it falls back to natural routing, or drops traffic for profiles that must fail closed.

**Request shapes**

| Shape | Used by | Contents |
| --- | --- | --- |
| Single destination | WAN TE, general endpoints | Destination (an address, a prefix, or a service name such as an LLM endpoint or a DNS name routed through a SASE gateway), constraint profile name or SR Policy color, optional bandwidth, optional group (SGT) where policy allows; tenant comes from identity, never from the request |
| Group (workload) | MRC, disjoint or co-routed sets | Workload ID, member endpoints, diversity and sharing requirements, lease duration; the group coordinator treats it as one group |

**Response contents.** Every result carries a path ID, the topology version used, the lease and its renewal deadline, programming-ready instructions (outer destination address, encapsulation flavor, SRH bytes when one is needed), the backup instruction, a metric summary (delay, IGP metric, hop count) and the diversity level achieved. Results can be returned in factored form: a set of path halves, a set of destination halves and a join rule the endpoint applies at send time, so a host with 1,024 peers and 256 paths stores 1,280 entries instead of 262,144. For MRC, each destination gets a carrier set rather than a single path.

**Status codes.** Typed gRPC details: `OUT_OF_POLICY`, `CAPABILITY_INSUFFICIENT`, `NO_PATH`, `RESERVATION_FAILED`, `PREEMPTED` and `DRAINING`.

**Notification at scale.** Agents keep an index from each link, node and SID to the path classes that use it. On a change, they recompute the affected classes and publish on per-class bus subjects, and each agent pushes the new instruction to its subscribed sessions. Work is proportional to affected classes, not endpoints. Endpoints that cannot hold a stream poll with a version token.

**Failure timescales.** Network fast reroute (TI-LFA) protects transit failures in sub-second time. The endpoint's backup instruction, with optional endpoint probes, covers failures the endpoint detects. DDTE re-optimizes within seconds.

**Avoiding herding.** For utilization-sensitive profiles, an agent hands out paths from a weighted set of near-equal candidates instead of sending every endpoint to the single best path. Most requests never involve bandwidth, because natural routing carries most traffic.

**State size.** Current leases are small: at roughly 256 bytes each (an estimate), 10 million leases is about 2.5 GB across shards. History is what grows large, and it stays in the bulk path.

## Security and trust model

Every request is authenticated and authorized, and every instruction DDTE issues is enforceable at the first operator-controlled hop. How much of the SR domain an endpoint may see depends on its trust tier.

| Tier | Example endpoints | Who writes the carrier | Enforcement |
| --- | --- | --- | --- |
| 1. Operator-managed | Headends; Cilium nodes and SmartNICs in an operator VPC; operator-managed CPEs and SD-WAN edges; enterprise laptops with an IT-managed eBPF agent | A DDTE agent or device the operator controls | At the endpoint; data-plane rules are optional defense in depth |
| 2. Tenant-managed | Bare-metal hosts where the tenant holds root | The tenant in data-center fabrics; in the WAN, the tenant writes only a binding SID (v1) | Shape rules at the first operator hop, as primary enforcement, in fabrics; binding SIDs keep the WAN SR domain closed |
| 3. Untrusted | Personal devices, IoT, mobile, third-party applications | Never the path: an endpoint with an encapsulation agent writes only a binding SID that steers its traffic to its PE or gateway, where the binding SID triggers an SR policy DDTE programs; an endpoint without an agent is steered at the PE or gateway | The SR domain stays closed; the path is never exposed |

A tier-3 binding SID can also select a service treatment, for example a path through a scrubbing center or a SASE service, rather than only a transport path.

**Authentication.** Identity-provider plugins: SPIFFE/SPIRE for workloads, X.509 device certificates for CPEs, gateways and routers, Cisco ISE for devices and their SGTs, and OIDC for operators. The identity service maps each identity to a tenant, a tier, a group and the constraint profiles it may use. An identity can be a host, a pod, an application or, through an agent's policy, a single flow: for example, a Cilium network policy that matches a flow and applies SRv6 TE. Flows aggregate at the endpoint, never in the agent: a flow-scoped identity is authorized against its own policy, but computation and leases are per path class, one lease per endpoint per path class however many flows share it. Which flow uses which path is the endpoint's choice, and lease renewals report the combined demand. Agents hold no per-flow state.

**Authorization.** Each request is checked against operator policy: allowed profile, allowed destination, bandwidth within quota, permitted group. A request that fails is denied with `OUT_OF_POLICY`. Rate limits apply per identity.

**Data-plane enforcement.** Data-plane checks matter most where an endpoint outside the operator's control writes its own carriers (tier 2). In data-center fabrics, where an MRC source may hold hundreds of carriers per destination, ingress shape rules (IPv6 bitmask ACLs) and egress checks confine those hosts. In the WAN, operator-managed (tier 1) endpoints write their own carriers and need no binding SIDs. Tenant-managed (tier 2) WAN endpoints receive binding SIDs in v1, so the SR domain stays closed without depending on PE ACL support. Exact-match ACLs on the few carriers a WAN source uses remain a later option once their scale has been measured on target PE platforms. Tier-1 endpoints rely on the endpoint itself, and data-plane rules are optional defense in depth. Where rules are used, regular carrier layouts with the tenant identifier in a predictable position keep rule counts small, and carriers that need an SRH are beyond what a mask can inspect. Source address validation applies to every endpoint-facing port. The IETF [SRv6 security considerations draft](https://datatracker.ietf.org/doc/html/draft-ietf-spring-srv6-security-19) is the threat-model baseline.

**Topology exposure.** By default, the endpoint API returns instructions, never topology: no graph names, vertex or edge IDs, or utilization summaries, which would leak network structure or reveal other tenants' activity. Policy can grant topology visibility to a tenant that has paid for it, such as a frontier-training customer on a dedicated cluster, scoped to the infrastructure that tenant owns. Workloads sensitive to traffic-analysis side channels belong in exclusive capacity tiers.

**Groups and SGTs.** A request may carry a group that maps to a Security Group Tag. The SGT rides in the SID argument field and is enforced at the egress node: a PE, CPE, firewall or CNI. In v1, group-to-SGT mappings come from operator configuration or ISE. The v2 allocation service imports those mappings and allocates fabric tenant identifiers from its own range, so the two never collide. ISE or another AAA system is reached through the identity-provider plugin interface.

**Debug mode.** For development and API testing, a server-side debug mode adds graph names, vertex and edge IDs, and allocation summaries to endpoint responses. It requires explicit server configuration and an operator credential with debug scope, marks every response as debug output, is audit-logged, and is refused when production identity providers are configured. A separate dev mode for the lab uses a static token and listens on loopback only unless overridden, so contributors can run the stack without identity infrastructure.

**Platform hardening.** mTLS between all components, least-privilege service identities, signed releases with SBOMs, and a published security policy for vulnerability reports.

## API surfaces

DDTE exposes three API surfaces with different callers, authentication, volume and stability rules. Each app defines its own services, but all apps share one vocabulary of common types, and one gateway per surface presents them as a single API.

| Surface | Callers | Authentication | Volume | Stability |
| --- | --- | --- | --- | --- |
| Endpoint API | Headends, hosts, pods, CPEs, gateways | mTLS with workload or device identity; rate-limited per identity | Very high | Highest: small and frozen early |
| Operator API | Operators, UIs, automation, MCP clients; also accepts operator-supplied topology files | OIDC with role-based access | Low | Evolves faster, versioned |
| Internal API | Platform services, apps, collectors | mTLS between service identities | High | May change between releases |

**API gateways.** Every external connection to the DDTE control system terminates at an API gateway; external clients never connect to internal components. Each external surface (endpoint and operator) has its own gateway, built on [Envoy](https://www.envoyproxy.io/) (Apache 2.0, CNCF) rather than custom code. A gateway enforces TLS on every connection, authenticates callers and checks their roles against an external AAA system through Envoy's external authorization, applies rate limits, hides the internal architecture, and load-balances across service replicas. It passes the verified identity to the services behind it; fine-grained policy, such as which constraint profiles, destinations and groups a tenant may use, stays in the identity and policy service. Every agent site has an endpoint gateway, either a regional Envoy in front of the site's agents or, in small deployments, a sidecar beside each agent; it holds the long-lived session streams; because clients replay their state on reconnect, sessions can move between agents without affinity. Components inside the boundary still authenticate each other with mTLS. Network feeds from routers to collectors (BMP, gNMI) are not HTTP and do not pass through the gateways; they are protected by layer-4 load balancing, ACLs and TLS for gNMI and the Service Layer API.

**Common types.** A shared package defines the request envelope, constraint-profile references, carriers and segment lists, the factored result form, leases, path IDs, endpoint capabilities and status details. A new app reuses these rather than inventing its own, so clients and SDKs work across apps.

**Operator API.** Manages policy, the attribute registry, constraint profiles, allocation plans, and views of reservations and groups. It also carries the push model: instantiating policies on headends that did not request them. Visualization data such as vertex and edge IDs lives here.

**REST.** Each gRPC service is also served as REST through generated gateways and published OpenAPI definitions.

**MCP.** Each app exposes an MCP server generated from annotations in its protobuf definitions, so the MCP tools cannot drift from the API. MCP is on the operator surface only, under the same role-based access. The first release, in v1.1, offers read and what-if operations; any change an AI agent proposes needs explicit approval.

**CLI.** `ddtectl` is one command-line tool across all apps, built on the Operator API and the Go SDK and kept in its own repository. Core commands cover the platform: topology, identity and policy, reservations and allocations. Each app ships a plugin subcommand group, in the style of kubectl plugins (`ddtectl wan-te …`, `ddtectl mrc …`), so a new app needs no change to the CLI's core. A debug flag shows debug-mode fields when the server allows them.

## Southbound programming targets

Southbound programmers are out-of-process plugins that apply desired state idempotently and report the state actually programmed. That report is what clients replay when they reconnect. Linux hosts are the v0.1 reference target, IOS-XR headends follow in v1.0, and eBPF/Cilium in v1.1.

| Target | Interface | Stage | Notes |
| --- | --- | --- | --- |
| IOS-XR headends | [Service Layer API](https://github.com/Cisco-Service-Layer/service-layer-objmodel): SR-TE policy service | v1.0 | Explicit segment lists and SRv6 binding SIDs, which also covers tier-3 binding-SID delivery on XR PEs. Policies are keyed by headend, color and endpoint; colors come from operator configuration, a mapping from path class to color |
| Linux hosts | Netlink seg6 routes (encapsulation) and seg6local (decapsulation into tenant tables) | v0.1 | Reference agent in `cmd/ddte-agent-linux/` |
| eBPF / Cilium | Cilium SRv6 datapath, or eBPF programs through cilium/ebpf | v1.1 | Non-Kubernetes workloads can use a local Cilium agent |
| Fabric switches | SONiC ACLs with arbitrary IPv6 masks ([sonic-swss #4404](https://github.com/sonic-net/sonic-swss/pull/4404)) | v2 | Emitted by the fabric policy emitter; NX-OS later |
| MRC NICs | AMD RDMA NICs; possibly NVIDIA ConnectX | v2 | Carrier sets installed through the NIC's privileged control interface, never by the tenant |
| Legacy headends | PCEP and BGP SR-policy gateway | v2 | Same agent APIs as any other headend |
| Later | VPP, DPUs, other vendors' headends | Later | Contributed adapters |

**Service Layer licensing.** The Service Layer API repository's LICENSE file reads "Cisco Confidential", but the project has permission to use the protobuf definitions: Bruce McDougall (Cisco Systems) gave consent on 2026-12-15 for use and redistribution of the protos, and of the Go code generated from them, in this Apache-2.0 repository. `NOTICE` records it, so outside contributors are not confused by the upstream license text. The protos are vendored unmodified in `third_party/cisco-service-layer/` at a pinned upstream commit and compiled with DDTE's own buf configuration, because the upstream Go module is not importable.

**Service Layer boundary.** Service Layer types stay at the edge. A collector, an adapter or a southbound programmer that talks to IOS XR may import `third_party/cisco-service-layer/`. Those types never appear in `api/`, `pkg/` or the normalized topology model; adapters convert them at the boundary.

## High availability and scale

No DDTE component synchronizes computation state with a peer. Agents recover from the topology feed plus client replay, and the small amount of durable state lives in replicated Postgres. The design target is millions of endpoint sessions.

| Failure | Behavior |
| --- | --- |
| Transit link or node | Network fast reroute carries traffic; agents see the topology change, recompute affected path classes, and push replacements that endpoints apply make-before-break |
| Endpoint or headend | The agent marks its state stale and starts a cleanup timer; a reconnect inside the timer replays and restores without a path change; otherwise reservations are released |
| Agent | Clients move to the next agent in their list and replay; the restarted agent rebuilds from a snapshot plus replay, and clients rebalance back |
| Session loss with both sides alive | Handled as the two cases above; the data plane keeps the last programmed state throughout |
| Platform database | Postgres replication with automatic failover; agents reconnect and refresh, which re-requests anything lost in the replication window; after total storage loss, refreshes rebuild the ledger with priority arbitration |
| Bus | JetStream clustering; agents reload from a snapshot if they miss changes |
| Platform, bus or database unavailable | Agents in direct mode keep current topology from the routers and keep computing; operator attributes age out by their TTLs; agents on the platform feed keep their last graph and answer from it until the feed returns |
| Direct topology source lost | The source's elements are held for a hold-down; the other sources keep the graph current; with every source lost past the hold-down, the agent falls back to the platform feed |
| Prolonged control-plane outage | Endpoint state timeout: fall back to natural routing, or fail closed for profiles that require it |

**Scaling dimensions**

- **Endpoints** scale with agents, added per region. Path-class caching means computation grows with distinct classes, not sessions.
- **Reservations** scale with path classes, because endpoints account against class reservations rather than reserving individually.
- **The graph** scales with the network, because endpoints attach at the edge rather than as graph nodes.
- **History** scales in the bulk analytics store, outside the real-time path.

**Geographic distribution.** Agents and bus leaf nodes run per region, close to clients. Platform services run in an active-standby pair of clusters, with database replication between sites. The specific Postgres high-availability tooling is a deployment choice, not part of the core.

**Deployment and packaging.** Every component ships as a container image. In production, a central Kubernetes cluster (or an active-standby pair) runs the platform services, the database and the bus core, while app agents run as distributed instances: regional Kubernetes clusters, or containers on servers near their clients. There are two deployable units. The platform (topology service, identity and operator API, Postgres, NATS, the collectors with GoBMP as a stateful set, and VictoriaMetrics) installs from a `platform` Helm chart into the central cluster. An agent site (the app's agent replicas and the site's Envoy endpoint gateway) installs from an `agent-site` chart into a regional cluster, or runs as a container image or static binary under systemd on a server in a PoP, since many regional sites have no Kubernetes. An agent site reaches the platform over mTLS and, in direct mode, its route reflectors. An umbrella chart installs both into one cluster for labs and small deployments. Labs keep single commands: Docker Compose for the platform and an agent on one machine, `helm install` on kind, and `make e2e-lab` for the containerlab traffic lab. A developer needs Docker, plus containerlab to run router topologies. Running an agent on the router itself, as a hosted application, is a possible later option.

## Observability, verification and simulation

DDTE must be able to prove that traffic took the path it issued, because constraints such as sovereignty and secure path are compliance claims. The path ID on every result is the thread that ties requests, programming and measurements together.

**DDTE's own telemetry.** OpenTelemetry metrics, logs and traces, with one trace per request across gateway, agent, identity and ledger. Every policy decision, allow or deny, goes to the audit log.

**Path verification.** In order of preference:

1. SRv6 Path Tracing on routers that support it, correlated by path ID.
2. Endpoint probes stamped with the path ID, offered as an optional service in the style of MRC's probing.
3. IPFIX records with SRv6 fields where neither is available. In the v0.1 lab, packet capture on the lab nodes stands in for all three.

**Analytics app.** Path analytics tracks the ECMP path set between endpoint pairs, reports changes and measures per-path delay. Topology analytics tracks change rates and maintains the persistent topology view.

**What-if and digital twin.** Two tiers:

- **Simulation:** a topology snapshot, a demand matrix and the same solvers the apps use, run in memory to sweep failure scenarios or demand growth at full scale.
- **Emulation:** containerlab topologies (XRd, SONiC-VS, FRR) that validate southbound programming end to end. SONiC-VS lacks some programming channels, which matters only for emulation.

**Metering.** A cost-per-Gb constraint implies counting bytes per tenant or path class. Accounting hooks draw on demand telemetry and host telemetry; each app defines its own model as its use case and endpoint types require.

## Codebase and community

DDTE is written in Go in a single repository, `github.com/segmentrouting/ddte`, with one binary and container image per component. A proto change and the code that uses it land in one pull request, and coding agents and contributors see the whole system in one place. Components with a different owner, language or release cadence live in their own repositories.

| Path | Contents | Stage |
| --- | --- | --- |
| `api/` | Protobuf schemas, buf configuration, generated Go code; a separate Go module so third-party agents import only the API | v0.1 |
| `cmd/ddte-platform/` | Platform services: topology service, identity and policy, operator API; later the reservation ledger, group coordinator, allocation service and fabric policy emitter | v0.1 |
| `cmd/ddte-replay/` | Replay collector | v0.1 |
| `cmd/ddte-wan-te/` | WAN TE agent | v0.1 |
| `cmd/ddte-agent-linux/` | Linux endpoint agent | v0.1 |
| `cmd/ddtectl/` | Command-line tool | v0.1 |
| `cmd/ddte-collector-slapi/`, `cmd/ddte-programmer-iosxr/` | Service Layer topology collector, IOS-XR programmer | v1.0 |
| `cmd/ddte-agent-cilium/` | Cilium agent | v1.1 |
| `cmd/ddte-mrc/` | MRC app | v2 |
| `internal/` | Private implementation, one package tree per component | v0.1 |
| `pkg/` | Public packages: graph, constraints, solvers, encoders | v0.1 |
| `deploy/` | Container builds and Helm charts | v0.1 |
| `lab/` | Datasets, generator, containerlab topologies, end-to-end and conformance tests | v0.1 |
| `docs/` | HLD, briefs, design proposals, handoffs, open questions | v0.1 |

Separate repositories: `ddte-sdk-python` (v1.1) and `ddte-gui`, community-owned, once the APIs stabilize.

**Module paths.** The main Go module is `github.com/segmentrouting/ddte`; `api/` is a separate module, `github.com/segmentrouting/ddte/api`, which the main module consumes through a `replace` directive during development. A vanity import domain would change every import path, so it is either adopted before v1 or not at all.

**Ownership and CI.** A `CODEOWNERS` file assigns reviewers per directory, and CI runs only the jobs a change's paths require.

**Contributions.** Contributors certify each commit with a Developer Certificate of Origin (DCO) sign-off, a `Signed-off-by` line, rather than signing a contributor license agreement. CI checks every commit in a pull request for the sign-off.

**Plugins.** Out-of-process gRPC plugins for collectors, enrichers, southbound programmers, identity-provider adapters and global optimizers: these gain language freedom and fault isolation and are not latency-critical. In-process Go interfaces for solvers, constraint evaluation and encoders, which run on every request.

**Lab and CI.** Containerlab topologies boot the stack in CI on every pull request. WAN TE starts from the [7-node XRd topology](https://github.com/segmentrouting/srv6-labs/tree/main/2-use-case-topologies/xrd) in srv6-labs, and MRC from the [2-plane 4x8 Clos](https://github.com/segmentrouting/srv6-mrc-emulator/tree/main/topologies/2p-4x8) in srv6-mrc-emulator. Those may need more memory than a laptop has, so the lab also provides a minimal topology of a few FRR or Linux nodes for day-to-day development. A BGP-LS dataset, recorded from the XRd lab (as GoBMP messages, and later as a Service Layer capture) plus a generator for larger synthetic topologies, lives in `lab/`; a replay collector publishes it onto the bus, so CI, coding agents and contributors without routers or XRd images get a full topology. Two conformance suites grow with the project: one for the Endpoint API, so agent authors can claim compatibility, and one that runs crafted carriers of every kind against every rule the fabric policy emitter produces.

**Community.** Apache 2.0 is the proposed license. Changes beyond small fixes go through lightweight design proposals in `docs/proposals/`. The project starts under segmentrouting and is structured so it can move to a neutral foundation such as LF Networking or the CNCF later.

## Prior art and public references

DDTE's design draws on public standards and open-source projects. Each pattern below has a public reference that implementers can consult directly.

| Pattern in DDTE | Public reference |
| --- | --- |
| Pull model over a central topology and API; multi-graph modeling of BGP and BGP-LS data | [Jalapeno](https://github.com/cisco-open/jalapeno), [GoBMP](https://github.com/sbezverk/gobmp) |
| Decentralized control with fate sharing between control and data planes; agents that take topology directly from the network | Krentsel et al., [A Decentralized SDN Architecture for the WAN](https://research.google/pubs/a-decentralized-sdn-architecture-for-the-wan), ACM SIGCOMM 2024 |
| Topology collection | BGP-LS, [RFC 9552](https://www.rfc-editor.org/rfc/rfc9552); SRv6 extensions, [RFC 9514](https://www.rfc-editor.org/rfc/rfc9514) |
| Client state replay on reconnect | PCEP state synchronization, [RFC 8231](https://www.rfc-editor.org/rfc/rfc8231) and [RFC 8232](https://www.rfc-editor.org/rfc/rfc8232) |
| Groups of related paths computed together | PCEP association groups, [RFC 8697](https://www.rfc-editor.org/rfc/rfc8697); diversity, [RFC 8800](https://www.rfc-editor.org/rfc/rfc8800) |
| Central bandwidth accounting with atomic reservations | Stateful PCE, [RFC 8231](https://www.rfc-editor.org/rfc/rfc8231); ordinary database transactions |
| Auto-bandwidth | [RFC 8733](https://www.rfc-editor.org/rfc/rfc8733); [SR-TE and SRv6 update draft](https://datatracker.ietf.org/doc/draft-ietf-pce-stateful-pce-autobw-update/) |
| Natural routing with Flex-Algo | [RFC 9350](https://www.rfc-editor.org/rfc/rfc9350) |
| SRv6 network programming and uSID | [RFC 8986](https://www.rfc-editor.org/rfc/rfc8986), [RFC 9800](https://www.rfc-editor.org/rfc/rfc9800) |
| Host-originated SRv6 with packet spraying | [OCP MRC specification](https://www.opencompute.org/documents/ocp-mrc-1-0-pdf), [srv6-mrc-emulator](https://github.com/segmentrouting/srv6-mrc-emulator) |
| SRv6 security baseline | [SRv6 security considerations draft](https://datatracker.ietf.org/doc/html/draft-ietf-spring-srv6-security-19) |

## Open questions

Design questions whose answers would change this document. When one is decided, the text above is updated to say the answer and the item is removed from this list. Implementation questions are in `docs/open-questions.md`, and settled implementation decisions in `docs/decisions.md`.

- [ ] **Service Layer BGP-LS coverage.** Confirm from a capture of the 22-node lab that `SLBgplsTopoNotifStream` carries what DDTE's model needs (nodes, links with delay and bandwidth, SRv6 locators and SIDs, Flex-Algo definitions, SR policy data), and which of GoBMP's fields it lacks. The capture is stored under `lab/datasets/srv6-labs-22/` and the findings go in `docs/notes/slapi-bgpls-mapping.md`.
- [ ] **IOS XR traffic accounting.** The model is `Cisco-IOS-XR-fib-common-oper:cef-accounting`, with per-locator counters per outgoing interface. Still to confirm with SR Eng before the v1.0 telemetry design: the release and configuration that enable it, whether a per-uSID view exists, streaming mode and minimum interval, and whether IOS XR also exposes the per-segment-list headend counters the DDM draft uses for SR Policies. Questions are listed in `docs/notes/srv6-traffic-accounting.md`.
- [ ] **PCEP to the TE agent.** The DDTE draft lets router headends reach their TE agent over PCEP, as a PCC delegating to a stateful PCE (RFC 8231, 8664, 9603), as well as over an API. This HLD plans a PCEP gateway for v2 and pushes to IOS XR headends through the Service Layer API in v1.0. Should the TE agent speak PCEP in v1.0, so IOS XR headends can delegate their SR Policies, including on-demand ones, directly?
- [ ] **Encoding of reserved paths.** The DDTE draft makes bandwidth-reserved paths strict, built from adjacency segments with no ECMP. The brief's encoding rules allow a uN where the shortest path across a segment is unique, which saves SIDs and stays exact while the topology is unchanged. Keep the uN exception, or use adjacency segments only for reserved paths, as the draft does?
- [ ] **Design partners.** Which two or three early adopters outside the core team will run early releases and review the Endpoint API before it moves past `v1alpha1`? A partner per stage gives each release a real user: a service provider with an SRv6 uSID WAN on IOS XR (v1.0), an enterprise or cloud-native operator running Cilium (v1.1), and a neocloud building an AI backend fabric (v2).

**Deferred to the v2 design.** These affect only v2 components and do not block v1.

- [ ] **Allocation plan format.** How are data-center fabric allocation plans expressed? The plan must import the group-to-SGT mappings v1 takes from operator configuration or ISE, and allocate fabric tenant identifiers from its own range.
- [ ] **MRC placement.** Does the MRC app take placement from the scheduler (Slurm, Kubernetes) and allocate only carrier sets and slices, or also solve slice packing? The answer affects only the allocation service's MRC interface.

**Deferred to later releases.**

- [ ] **Federation API.** What does the API between DDTE instances look like, beyond exchanging reachability and path offers across portal edges, and how does it align with ISE federation work?
- [ ] **On-demand policies (ODN).** No IOS XR feature asks a controller for a policy when a headend sees a colored route with none configured, so DDTE does not handle ODN for now. Revisit if such a trigger appears.
