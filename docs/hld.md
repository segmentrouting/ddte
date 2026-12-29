# DDTE high-level design

Dec 21, 2026 · @Bruce McDougall · Draft 0.2

This is the project-level design: purpose, DDTE and the platform, OPEN, principles, phasing and architecture. Each component has its own design document (see Design documents).

## Purpose

This project currently builds two things that work together: DDTE, an SRv6 traffic-engineering app, and the platform, a use-case-agnostic SDN platform that DDTE and other apps plug into. Together they give any endpoint (a router headend, a host, a pod, a CPE, an application) SRv6 instructions computed against a live, multi-layer model of the network. The design is a hybrid of decentralized and centralized SDN, closer to BGP route reflection than to either extreme: not every router computing for itself, as in Google's dSDN, and not one controller computing for the whole network, but distributed app agents (DDTE's TE agents, MRC, and future apps) that make real-time and near-real-time decisions close to the endpoints they serve, backed by small central services of their own, such as DDTE's registries, and, where wanted, by the platform's infrastructure services and data processing (central collection, the topology record, identity and policy, telemetry). Decoupling them is expected to bring the scale and responsiveness that motivate dSDN and the extensibility that motivated [Jalapeno](https://github.com/cisco-open/jalapeno): new apps, data sources and attributes plug into a shared data platform without changing its core.

DDTE can interact with endpoints in either a pull or push model. In the pull model, which follows "Google Maps", the endpoint states what it needs, DDTE answers with forwarding instructions, and the endpoint programs its own forwarding. In the push model, DDTE programs the endpoint directly via standard mechanisms such as gRPC or at a later stage PCEP. The project is intended as the open reference and ecosystem layer for SRv6 decentralized SDN, hosted under [github.com/segmentrouting](https://github.com/segmentrouting).

## DDTE and the platform

DDTE is an app, and it runs on its own. The platform is optional: it extends DDTE and hosts other apps, and DDTE never depends on it. Without the platform, DDTE computes, reserves and programs paths; with it, DDTE gains capabilities it does not have alone.

| | DDTE (the app) | The platform |
| --- | --- | --- |
| Purpose | SRv6 traffic engineering, as the DDTE draft describes it | Infrastructure and data services for any SDN app, DDTE included |
| Distributed components | TE agents, each taking topology straight from the network: the Service Layer API from IOS XR route reflectors, and the IS-IS link-state database over gNMI for other vendors | The agents of other apps, such as MRC |
| Central components | `ddte-registry`: the bandwidth registry, the group registry, intent templates and the color map, and a basic policy; its Postgres database | Central topology collection (BGP and BGP-LS through BMP and GoBMP), the topology record and graph store, the attribute registry and enrichers, identity providers, tenants and security groups, the allocation service and fabric policy emitter, telemetry, analytics and what-if, a GUI |
| Endpoint and headend interfaces | IOS XR programmer, Linux and Cilium host agents, `ddtectl` | Southbound programmers for other apps, such as fabric ACLs and MRC NICs |
| Smallest deployment | TE agents at each site; `ddte-registry` and Postgres centrally | The platform's central services, plus the apps it hosts |

**What the platform adds to DDTE.** Operator-defined attributes, such as sovereignty or carbon footprint, in intent-template constraints; identity providers, tenants and security groups beyond DDTE's mTLS and policy file; measured link utilization for congestion response; a central collection of BGP tables (ipv4 and ipv6 unicast, VPN AFI/SAFIs, etc.) and EPE data for egress engineering or internet and cloud TE. The platform's topology feed can act as another source to augment TE agents. The platform would support additional applications like analytics, capacity planning, and what-if scenario modeling and demand matrix. DDTE uses each through a platform API, and goes without these kinds of services when the platform is absent.

**The rule.** DDTE never depends on the platform: no TE agent or registry needs a platform service to start, compute, reserve or program. Topology flows from the network to the TE agents, and the platform's topology record is built from its own feeds; the platform is never a step between the network and a TE agent. Both live in this repository for now, behind a boundary a lint rule enforces: DDTE packages never import platform packages. The platform moves to its own repository once the v1.0 DDTE core runs without it (see Codebase and community).

In OPEN's terms, DDTE is the core of Engineer, and the platform carries Observe and Plan alongside the services other apps share.

## OPEN and DDTE

This project is the open-source implementation of DDTE within the OPEN framework. Both are described in Internet-Drafts published in December 2026; they are individual submissions, with no IETF standing yet.

- **OPEN** ([draft-clad-srv6ops-open](https://datatracker.ietf.org/doc/draft-clad-srv6ops-open/)), Observe, Plan, and Engineer SRv6 Networks, is a framework of three functions. *Observe* uses data-plane counters and probes: every node counts traffic toward each locator prefix, every headend counts traffic per segment list, and STAMP measures delay, loss and liveness per ECMP path. *Plan* runs capacity planning and planned maintenance as what-if analysis on the demand matrix, which the Deterministic Demand Matrix draft ([draft-williams-srv6ops-srv6-ddm](https://datatracker.ietf.org/doc/draft-williams-srv6ops-srv6-ddm/)) computes from those counters. *Engineer* keeps most traffic on IGP shortest paths, uses Flex-Algo and SR Policies for specific requirements, handles congestion with tactical TE and auto-bandwidth ([draft-venkateswaran-spring-srv6-autobw](https://datatracker.ietf.org/doc/draft-venkateswaran-spring-srv6-autobw/)), and computes SR Policy paths with decentralized TE agents.
- **DDTE** ([draft-sidor-spring-ddte](https://datatracker.ietf.org/doc/draft-sidor-spring-ddte/)), a Decentralized Disaggregated architecture for SRv6 Traffic Engineering, is that TE architecture. Headends (routers or hosts) request paths from a TE agent over PCEP or an API, and install the segment lists and weights it returns. A TE agent serves a set of headends like a route reflector, learns topology from BGP-LS, and keeps no persistent state. A bandwidth registry keeps the ledger of reservations per link and per priority and admits each one atomically across every link of its segment lists, without knowing segment lists or intents. A group registry designates one TE agent per association group, so related SR Policies from different headends are computed together. Transit nodes keep no per-path state. The comparison with RSVP-TE over SR is in [draft-venkateswaran-spring-comparison-ddte-rsvp](https://datatracker.ietf.org/doc/draft-venkateswaran-spring-comparison-ddte-rsvp/).

| Draft term | Where it is designed | Stage |
| --- | --- | --- |
| Observe | The platform's collectors, topology service and telemetry pipeline: [Topology and data collection](design/topology.md), [Observe and Plan](design/observe-plan.md) | v0.1, v1.1 |
| Plan | The platform's analytics app, demand matrix and what-if, with counters collected from v1.0: [Observe and Plan](design/observe-plan.md) | v2 |
| TE agent | DDTE's agent, `ddte-te-agent`: [Apps and path computation](design/apps.md) | v0.1 |
| Intent template | [Apps and path computation](design/apps.md) | v0.1 |
| Bandwidth registry, group registry | [ddte-registry](design/registry.md) | v1.0 |
| Association group, designated TE agent | [Endpoint interaction and APIs](design/apis.md), [ddte-registry](design/registry.md) | v1.0 |
| Headend | An endpoint: a router headend, or a host running an agent: [Endpoint interaction and APIs](design/apis.md) | v0.1 (hosts), v1.0 (routers) |

Beyond the drafts, DDTE adds the pull model with leases for hosts and other endpoints, and intent templates written as CEL constraints; the platform adds a multi-source topology record, operator attributes, identity and trust tiers, and later MRC. The project and codebase took the DDTE name in December 2026, replacing DSDN, and use the drafts' terms throughout.

## Goals and non-goals

**Goals**

- **Use-case agnostic.** DDTE, for SRv6 traffic engineering, is the first app. MRC, service chaining, VPC augmentation and others arrive as separate apps, using the platform where their use case needs it.
- **Endpoint agnostic.** Any endpoint can consume DDTE's SDN services: routers, switches, TE headends, hosts, VMs, CNIs, pods, SmartNICs and DPUs, CPEs, SD-WAN edges, and cloud or Kubernetes gateways.
- **Pull and push.** Endpoints request instructions and program them themselves (pull). DDTE can also program endpoints directly (push), driven by operator intent.
- **Extensible constraints.** Operators add attributes such as sovereignty, carbon, cost or secure path to nodes and links without changing code.
- **SRv6-first, transport-extensible.** Paths are computed as abstract paths and rendered by encoders; SRv6 uSID is the first encoder.
- **Secure by design.** Every request is authenticated and authorized, and every issued instruction is enforceable in the data plane.
- **Production grade.** High availability, horizontal scale to millions of endpoints, and full observability are design requirements, not later features.
- **Easy to contribute to.** A developer runs the stack and a small lab topology on one machine with Docker and containerlab, behind stable, versioned APIs. Production deployments run on Kubernetes (see [High availability, scale and deployment](design/deployment.md)).

**Non-goals**

- A graphical UI. The APIs are designed so community projects can build one.
- Replacing the IGP or BGP where they run. In WAN and front-end data-center networks, natural routing stays the default for most traffic. AI backend fabrics running MRC may have no routing protocols at all; there, DDTE supplies the paths over static, topology-derived forwarding, and where no topology feed exists either, an operator supplies the topology as a file (see [Topology and data collection](design/topology.md)).
- Making per-packet or per-flow forwarding decisions. DDTE hands endpoints paths or sets of paths, and the endpoint chooses which packet or flow uses which: for example, headend routers performing PBR-into-SRv6-policy, MRC spraying packets across its EV set, or a Cilium policy steering a matched flow onto an SRv6 path.
- Depending on proprietary vendor features. DDTE consumes them as optional inputs where they are exposed.
- Reproducing earlier prototypes. [Jalapeno](https://github.com/cisco-open/jalapeno) and [syd](https://github.com/jalapeno/syd) inform the design but do not constrain it. Reuse their ideas, such as Jalapeno's mapping of BGP AFI/SAFI data into the graph and syd's programming-ready response fields, not their code structure. syd's pinning of flows to paths predates MRC and does not apply to it.

## Design principles

These eleven principles guide component decisions. They are defaults, not absolutes: an app may depart from one when its use case requires it, and its design says so. When two principles conflict, the earlier one wins.

1. **Secure by design.** No endpoint receives an instruction it is not authorized for. When an endpoint outside the operator's control writes its own carriers, every instruction issued to it can be checked at the first operator-controlled hop by a small, shape-based rule. For headends and operator-managed endpoints, data-plane checks are optional defense in depth.
2. **Natural routing first, where routing runs.** In WAN and front-end data-center networks, most traffic follows IGP or BGP shortest paths and ECMP, broad intents use Flex-Algo, and explicit paths are issued only where a requirement needs them; bandwidth awareness is the exception. Apps for fabrics without routing protocols, such as MRC, issue explicit paths by design.
3. **Separate collection, state, computation and programming.** Data collection, topology storage, path computation and device programming are independent components joined by versioned schemas, so each evolves and scales on its own.
4. **Apps on an optional platform.** Each use case is an app with its own engine, plus any small central services of its own, as DDTE has `ddte-registry`. The platform offers shared services (topology record, attributes, identity, allocation, telemetry); an app uses them where its use case needs them, and DDTE runs without any of them. Apps never use each other's internals.
5. **Topology from the network to the agents.** An app's agents collect topology themselves, straight from the network, and keep working when anything central is down, following the fate-sharing argument of Google's decentralized SDN work. The platform collects topology centrally, with BMP through GoBMP, for its own record, for analytics, and for apps that need a central view, such as the BGP tables for egress TE; it consumes the network's topology and is never a step between the network and a TE agent. Every source produces the same model with the same keys.
6. **Stateless agents, recoverable state.** Computation agents keep no persistent state. On restart they rebuild from the topology feed plus state replayed by their clients. The only durable shared state is small: reservations and association group assignments in `ddte-registry`, and allocations and policy in the platform. MRC follows the same pattern: NIC agents replay the carrier sets they have installed, and tenant slice and carrier-set allocations live in the allocation service.
7. **Distributed where scale or responsiveness requires it.** TE agents run regionally and close to their clients, in the style of BGP route reflectors, with no single computation bottleneck. MRC splits the same way at a finer grain: a central MRC service coordinates workloads at placement time, and an agent on every host or NIC computes that NIC's entropy-value set and programs its forwarding, SRv6 encapsulation and packet spraying.
8. **Paths are abstract; encodings are pluggable.** Solvers produce paths over the graph. Encoders render them as SRv6 uSID carriers today and other transports later.
9. **Extensible without forking.** New attributes, constraints, data sources and southbound targets are added through registered schemas, expressions and plugins.
10. **API-first and versioned.** Every interaction crosses a typed, versioned gRPC API. Schemas are the contract with contributors.
11. **Vendor-neutral.** Multi-vendor support is designed in from the start. Vendor-specific capabilities are optional inputs that improve results when present and degrade gracefully when absent.

## Scope and phasing

The project ships in six stages, starting with a lab milestone (v0.1) that proves the pull model end to end on open-source routers. Each stage has a DDTE part and a platform part. In v0.1 the TE agent took its topology from the platform; from v1.0, DDTE's part never depends on the platform's, and DDTE with the platform is a separate, tested configuration. The phasing is a proposal; dates are set once the core team is staffed.

| Stage | Apps and use cases | Southbound | Platform | Exit criterion |
| --- | --- | --- | --- | --- |
| v0.1 lab MVP | DDTE: single-destination requests, intent templates with one operator-defined attribute | Linux seg6 agent | Topology from BGP-LS through GoBMP (the IOS XR Service Layer feed follows in v1.0), BGP-LS dataset and replay collector, graph store, bus, dev-mode auth | In containerlab, a Linux host requests a low-latency path that honors a custom attribute, programs seg6, and packet capture on the lab nodes confirms the path |
| v1.0 | DDTE core, with no platform: TE agents with their own topology feed (the IOS XR Service Layer API; recorded feeds for labs and CI), `ddte-registry` with the bandwidth and group registries, intent templates and the color map; path diversity, guaranteed bandwidth, weighted segment lists, association groups, binding-SID delivery for tier-2 endpoints, HA | IOS-XR headends | Topology recovery for the central BMP feed and GoBMP's NATS security; DDTE with the platform keeps v0.1's integration working (operator attributes, the platform's topology feed) | Production-ready DDTE for IOS-XR headends with no platform deployed |
| v1.1 | DDTE: the IS-IS link-state database over gNMI as a TE agent feed for non-IOS-XR routers; the agent conformance suite | None new | Telemetry (gNMI through Telegraf into VictoriaMetrics), traffic demand and path verification; enricher plugins; identity providers and tenants; the Apache AGE graph; operator topology files | DDTE with other vendors' route reflectors and third-party agents verified by the conformance suite; the platform's telemetry and identity providers in production |
| v1.2 | DDTE for operator-managed hosts through Cilium; DDTE pushing paths to a non-Cisco device | eBPF/Cilium agent; SONiC first | Read-only MCP | DDTE for operator-managed hosts through Cilium, and SRv6 paths programmed on SONiC switches, verified in containerlab with SONiC-VS |
| v2 | DDTE: auto-bandwidth, tactical optimization. Platform apps: MRC; analytics (persistent topology view, path analytics, what-if) | MRC on AMD RDMA NICs (possibly NVIDIA ConnectX); fabric ACLs on SONiC; PCEP and BGP SR-policy gateway | Allocation service with DC fabric plans, fabric policy emitter, ISE and SGT integration | Multi-tenant AI fabric with tenant-managed hosts enforced in the fabric |
| Later | Service chains with SGTs, VPC and Isovalent Private Networks augmentation, federation, metering | Additional vendors, DPUs, VPP | Digital twin, additional transports | Driven by contributors and design partners |

## Architecture overview

DDTE's TE agents compute close to the endpoints they serve, each from its own in-memory copy of the topology taken straight from the network, and share one small central service, `ddte-registry`. The platform runs beside them: its collectors feed a central topology record, it merges operator attributes and telemetry, and it runs the shared services that extend DDTE and that other apps use. Endpoints and operators reach the apps through two gateways. Other apps, such as MRC, are distributed in the same way and use the platform where their use case needs it; the platform also supports centralized apps, such as analytics.

![DDTE architecture: DDTE and the optional platform](./images/ddte-architecture.svg)

Requests flow down from endpoints through the gateways to regional app agents. Topology flows from the network straight to each agent, and separately through the platform's collectors and bus to its topology record (see [Topology and data collection](design/topology.md)). Southbound programmers apply what apps decide and report back what is actually programmed.

## Design documents

Each component has its own design in `docs/design/`, and each design lists its own open questions.

| Document | Covers | Stages |
| --- | --- | --- |
| [Topology and data collection](design/topology.md) | Topology model, layers and portal edges, attributes, versioning and the graph store; TE agent feeds and the platform's central collection, collectors, source tracking; the message bus and schemas | v0.1 onward |
| [ddte-registry](design/registry.md) | DDTE's central service: the bandwidth registry, the group registry, intent templates and the color map, the basic policy | v1.0 |
| [Platform services](design/platform-services.md) | Topology service, identity and policy, allocation service and plans, fabric policy emitter | v0.1 to v2 |
| [Apps and path computation](design/apps.md) | App contract and agents; DDTE's TE agent: weighted segment lists, colors and intent templates, congestion response, auto-bandwidth; MRC and analytics; the computation library and encoders | v0.1 to v2 |
| [Endpoint interaction and APIs](design/apis.md) | Session lifecycle, request shapes and association groups, responses and status codes, notification at scale; API surfaces and gateways, common types, operator API, REST, MCP, CLI | v0.1 onward |
| [Security and trust](design/security.md) | Trust tiers, authentication and authorization, data-plane enforcement, topology exposure, security groups and SGTs, debug and dev modes, platform hardening | v0.1 onward |
| [Southbound programming](design/southbound.md) | Programmers for IOS XR, Linux, Cilium, SONiC and MRC NICs; Service Layer licensing and boundary | v0.1 to v2 |
| [Observe and Plan](design/observe-plan.md) | Telemetry and demand collection, real-time and bulk paths, export; DDTE's own telemetry, path verification, analytics, what-if and metering | v1.1 to v2 |
| [High availability, scale and deployment](design/deployment.md) | Failure handling, scaling dimensions, geographic distribution, deployable units and packaging | v1.0 |

## Security in brief

Every request is authenticated and authorized, and every instruction DDTE issues is enforceable at the first operator-controlled hop. Endpoints fall into three trust tiers. Operator-managed endpoints, such as headends, write their own carriers, and data-plane rules are optional defense in depth. Tenant-managed endpoints are confined by shape rules at the first operator hop in data-center fabrics, and write only binding SIDs in the WAN. Untrusted endpoints never see a path: at most they write a binding SID that steers their traffic to a PE or gateway. The endpoint API returns instructions, never topology, except that tier-1 endpoints may receive the segment types and node and adjacency identifiers of their own paths. The details are in [Security and trust](design/security.md).

## Codebase and community

DDTE and the platform are written in Go in a single repository for now, `github.com/segmentrouting/ddte`, with one binary and container image per component. A proto change and the code that uses it land in one pull request, and coding agents and contributors see the whole system in one place. Components with a different owner, language or release cadence live in their own repositories.

| Path | Contents | Stage |
| --- | --- | --- |
| `api/` | Protobuf schemas, buf configuration, generated Go code; a separate Go module so third-party agents import only the API | v0.1 |
| `cmd/ddte-platform/` | The platform: topology service, identity and policy, operator API; later the allocation service and fabric policy emitter | v0.1 |
| `cmd/ddte-registry/` | DDTE's central service: bandwidth registry, group registry, intent templates and the color map | v1.0 |
| `cmd/ddte-replay/` | Replay collector | v0.1 |
| `cmd/ddte-te-agent/` | DDTE's TE agent | v0.1 |
| `cmd/ddte-agent-linux/` | Linux endpoint agent | v0.1 |
| `cmd/ddtectl/` | Command-line tool | v0.1 |
| `cmd/ddte-collector-slapi/`, `cmd/ddte-programmer-iosxr/` | Service Layer capture tool, which records the feed into datasets; IOS-XR programmer | v1.0 |
| `cmd/ddte-agent-cilium/` | Cilium agent | v1.2 |
| `cmd/ddte-mrc/` | MRC app | v2 |
| `internal/` | Private implementation, one package tree per component | v0.1 |
| `pkg/` | Public packages: graph, constraints, solvers, encoders | v0.1 |
| `deploy/` | Container builds and Helm charts | v0.1 |
| `lab/` | Datasets, generator, containerlab topologies, end-to-end and conformance tests | v0.1 |
| `docs/` | HLD, component designs (`design/`), briefs, design proposals, handoffs, decisions, open questions | v0.1 |

Separate repositories: `ddte-sdk-python` (v1.1) and `ddte-gui`, community-owned, once the APIs stabilize.

**DDTE and platform boundary.** DDTE's code (the TE agent, `ddte-registry`, the endpoint agents, the computation library and the topology adapters) never imports the platform's (the topology service, identity providers, attribute registry and other platform services), and a lint rule enforces it. Once the v1.0 DDTE core runs without the platform, the platform moves to its own repository, which imports DDTE's modules; this repository keeps DDTE. The platform's name is still to be chosen.

**Module paths.** The main Go module is `github.com/segmentrouting/ddte`; `api/` is a separate module, `github.com/segmentrouting/ddte/api`, which the main module consumes through a `replace` directive during development. A vanity import domain would change every import path, so it is either adopted before v1 or not at all.

**Ownership and CI.** A `CODEOWNERS` file assigns reviewers per directory, and CI runs only the jobs a change's paths require.

**Contributions.** Contributors certify each commit with a Developer Certificate of Origin (DCO) sign-off, a `Signed-off-by` line, rather than signing a contributor license agreement. CI checks every commit in a pull request for the sign-off.

**Plugins.** Out-of-process gRPC plugins for collectors, enrichers, southbound programmers, identity-provider adapters and global optimizers: these gain language freedom and fault isolation and are not latency-critical. In-process Go interfaces for solvers, constraint evaluation and encoders, which run on every request.

**Lab and CI.** Containerlab topologies boot the stack in CI on every pull request. DDTE starts from the [7-node XRd topology](https://github.com/segmentrouting/srv6-labs/tree/main/2-use-case-topologies/xrd) in srv6-labs, and MRC from the [2-plane 4x8 Clos](https://github.com/segmentrouting/srv6-mrc-emulator/tree/main/topologies/2p-4x8) in srv6-mrc-emulator. Those may need more memory than a laptop has, so the lab also provides a minimal topology of a few FRR or Linux nodes for day-to-day development. A BGP-LS dataset, recorded from the XRd lab (as GoBMP messages, and later as a Service Layer capture) plus a generator for larger synthetic topologies, lives in `lab/`; a replay collector publishes it onto the bus, so CI, coding agents and contributors without routers or XRd images get a full topology. Two conformance suites grow with the project: one for the Endpoint API, so agent authors can claim compatibility, and one that runs crafted carriers of every kind against every rule the fabric policy emitter produces.

**Community.** Apache 2.0 is the proposed license. Changes beyond small fixes go through lightweight design proposals in `docs/proposals/`. The project starts under segmentrouting and is structured so it can move to a neutral foundation such as LF Networking or the CNCF later.

## Prior art and public references

DDTE's design draws on public standards and open-source projects. Each pattern below has a public reference that implementers can consult directly.

| Pattern in DDTE | Public reference |
| --- | --- |
| Pull model over a central topology and API; multi-graph modeling of BGP and BGP-LS data | [Jalapeno](https://github.com/cisco-open/jalapeno), [GoBMP](https://github.com/sbezverk/gobmp) |
| Decentralized control with fate sharing between control and data planes; agents that take topology directly from the network | Krentsel et al., [A Decentralized SDN Architecture for the WAN](https://research.google/pubs/a-decentralized-sdn-architecture-for-the-wan), ACM SIGCOMM 2024 |
| Topology collection | BGP-LS, [RFC 9552](https://www.rfc-editor.org/rfc/rfc9552); SRv6 extensions, [RFC 9514](https://www.rfc-editor.org/rfc/rfc9514) |
| Client state replay on reconnect | PCEP state synchronization, [RFC 8231](https://www.rfc-editor.org/rfc/rfc8231) and [RFC 8232](https://www.rfc-editor.org/rfc/rfc8232) |
| SR Policies: candidate paths, preference, binding SIDs, weighted segment lists | [RFC 9256](https://www.rfc-editor.org/rfc/rfc9256); candidate paths signaled in PCEP, [RFC 9862](https://www.rfc-editor.org/rfc/rfc9862), and in BGP, [RFC 9830](https://www.rfc-editor.org/rfc/rfc9830) |
| Groups of related paths computed together | PCEP association groups, [RFC 8697](https://www.rfc-editor.org/rfc/rfc8697); diversity, [RFC 8800](https://www.rfc-editor.org/rfc/rfc8800) |
| Central bandwidth accounting with atomic reservations | Stateful PCE, [RFC 8231](https://www.rfc-editor.org/rfc/rfc8231); ordinary database transactions |
| Auto-bandwidth | [RFC 8733](https://www.rfc-editor.org/rfc/rfc8733); [SR-TE and SRv6 update draft](https://datatracker.ietf.org/doc/draft-ietf-pce-stateful-pce-autobw-update/) |
| Natural routing with Flex-Algo | [RFC 9350](https://www.rfc-editor.org/rfc/rfc9350) |
| SRv6 network programming and uSID | [RFC 8986](https://www.rfc-editor.org/rfc/rfc8986), [RFC 9800](https://www.rfc-editor.org/rfc/rfc9800) |
| Host-originated SRv6 with packet spraying | [OCP MRC specification](https://www.opencompute.org/documents/ocp-mrc-1-0-pdf), [srv6-mrc-emulator](https://github.com/segmentrouting/srv6-mrc-emulator) |
| SRv6 security baseline | [SRv6 security considerations draft](https://datatracker.ietf.org/doc/html/draft-ietf-spring-srv6-security-19) |

## Open questions

Cross-cutting design questions, whose answers would change this document. Questions about one component are in that component's design. When a question is decided, the text changes to say the answer and the item is removed. Implementation questions are in `docs/open-questions.md`, and settled implementation decisions in `docs/decisions.md`.

- [ ] **Design partners.** Which two or three early adopters outside the core team will run early releases and review the Endpoint API before it moves past `v1alpha1`? A partner per stage gives each release a real user: a service provider with an SRv6 uSID WAN on IOS XR (v1.0), an enterprise or cloud-native operator running Cilium (v1.2), and a neocloud building an AI backend fabric (v2).

**Deferred to later releases.**

- [ ] **Federation API.** What does the API between DDTE instances look like, beyond exchanging reachability and path offers across portal edges, and how does it align with ISE federation work?
