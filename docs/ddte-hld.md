# DDTE high-level design

Dec 28, 2026 · @Bruce McDougall · Draft 0.3

DDTE (Decentralized Disaggregated Traffic Engineering) is the distributed traffic-engineering app that provides OPEN's Engineer function. This document describes DDTE as this project builds it. The [overview](hld.md) covers OPEN, the platform, and the goals, principles, phasing and architecture DDTE shares with it; the component designs in `docs/design/` hold the detail.

## Purpose

**DDTE** ([draft-sidor-spring-ddte](https://datatracker.ietf.org/doc/draft-sidor-spring-ddte/)), a Decentralized Disaggregated architecture for SRv6 Traffic Engineering, is the TE architecture of OPEN's Engineer function. Headends (routers or hosts) request paths from a TE agent over PCEP or an API, and install the segment lists and weights it returns. A TE agent serves a set of headends like a route reflector, learns topology from BGP-LS, and keeps no persistent state. A bandwidth registry keeps the ledger of reservations per link and per priority and admits each one atomically across every link of its segment lists, without knowing segment lists or intents. A group registry designates one TE agent per association group, so related SR Policies from different headends are computed together. Transit nodes keep no per-path state. The comparison with RSVP-TE over SR is in [draft-venkateswaran-spring-comparison-ddte-rsvp](https://datatracker.ietf.org/doc/draft-venkateswaran-spring-comparison-ddte-rsvp/).

DDTE can interact with endpoints in either a pull or push model. In the pull model, which follows "Google Maps", the endpoint states what it needs, DDTE answers with forwarding instructions, and the endpoint programs its own forwarding. In the push model, DDTE programs the endpoint directly via standard mechanisms such as gRPC or at a later stage PCEP. Beyond the drafts, DDTE adds the pull model with leases for hosts and other endpoints, and intent templates written as CEL constraints. DDTE runs on its own and never depends on the platform (see the rule in the [overview](hld.md#ddte-and-the-platform)).

## Components

| Component | What it does | Design |
| --- | --- | --- |
| TE agents (`ddte-te-agent`) | Run regionally, close to the headends they serve, in the style of BGP route reflectors. Each takes topology straight from the network (the Service Layer API from IOS XR route reflectors in v1.0, the IS-IS link-state database over gNMI in v1.1, a recorded feed for labs and CI), computes paths in memory, and keeps no persistent state | [Apps and path computation](design/apps.md), [Topology and data collection](design/topology.md) |
| `ddte-registry` | DDTE's one central service, with its own Postgres database: the bandwidth registry, the group registry, intent templates and the color map, and the basic policy it distributes to every TE agent | [ddte-registry](design/registry.md) |
| Endpoint and headend interfaces | The Endpoint API (sessions, leases, replay), the IOS XR programmer, and the Linux and Cilium host agents | [Endpoint interaction and APIs](design/apis.md), [Southbound programming](design/southbound.md) |
| `ddtectl` | The operator's command-line tool: intent templates, the color map, reservations and association groups | [Endpoint interaction and APIs](design/apis.md) |

The smallest deployment is TE agents at each site, with `ddte-registry` and its Postgres centrally.

## Terms

DDTE uses the drafts' terms throughout.

| Draft term | Where it is designed | Stage |
| --- | --- | --- |
| TE agent | DDTE's agent, `ddte-te-agent`: [Apps and path computation](design/apps.md) | v0.1 |
| Intent template | [Apps and path computation](design/apps.md) | v0.1 |
| Bandwidth registry, group registry | [ddte-registry](design/registry.md) | v1.0 |
| Association group, designated TE agent | [Endpoint interaction and APIs](design/apis.md), [ddte-registry](design/registry.md) | v1.0 |
| Headend | An endpoint: a router headend, or a host running an agent: [Endpoint interaction and APIs](design/apis.md) | v0.1 (hosts), v1.0 (routers) |

## How a request is served

1. An endpoint, a router headend or a host running an agent, opens an mTLS session with the first reachable TE agent in its list, declares its capabilities once, and replays the paths it has installed.
2. It asks for a path: a destination and an intent template, or, from a router headend, an SR Policy's color and endpoint, which the color map turns into a template. It may ask for bandwidth, a priority and an association group.
3. The agent authorizes the request from its copy of the basic policy, computes a path on its own topology, and, if bandwidth is requested, reserves it in `ddte-registry`, on every link of the path or none.
4. It returns an explicit candidate path: segment lists with weights, a backup, and a lease. The endpoint programs it, or the IOS XR programmer installs it on the headend.
5. The agent pushes a replacement when the topology changes. If the agent fails, the endpoint moves to the next agent in its list and replays, and its paths and reservations carry over.

The details are in [Endpoint interaction and APIs](design/apis.md) and [ddte-registry](design/registry.md).

## How DDTE turns a path into SIDs

A TE agent works in two steps. It first computes a path: it takes the topology of the algorithm the intent template names (plain IGP routing, or a Flex-Algo the routers compute), removes the routers and links the template's filters exclude, and finds the best path by the template's metric. It then encodes that path as the shortest SID list that makes the routers' own forwarding follow it. The second step is where DDTE's traffic engineering shows, and it rests on one fact: a router that receives a packet for a uN SID it does not own forwards it over all of its equal-cost shortest paths. A uN says "get to this router your own way"; a uA says "cross this one link".

The encoding rules follow, numbered as the TE scenarios cite them. They apply to SRv6 uSID carriers in the F3216 format (a 32-bit block, then six 16-bit uSIDs).

1. **Natural routing first.** When the routers' own shortest path, in the requested algorithm, already satisfies the request, DDTE sends one uN: the destination's, in that algorithm's block. A request that only selects a Flex-Algo is always this case; the routers compute the plane, and DDTE adds nothing explicit. Equal-cost shortest paths are fine here, and the routers share load across them.
2. **Waypoints when the best path is not the routers' shortest path.** When the template's metric, a router to include or avoid, or an operator-attribute filter makes the best path differ from the routers' shortest path, DDTE reduces the path to the fewest uN waypoints whose shortest-path segments reproduce it hop for hop. A segment is usable only if the path is a shortest path between its ends and every equal-cost alternative also satisfies the request, because the routers may use any of them.
3. **A uA only where no uN can do the job.** A hop gets a uA when:
   - it is on no shortest path between its two ends, so no waypoint can steer traffic onto it (for example, the only allowed link costs more than another route);
   - it is one of several parallel links between the same two routers and a uN would not take it: it costs more than a sibling, or a constraint such as sovereignty excludes an equal-cost sibling;
   - its segment must be exact and the segment's shortest path is not unique. A path is exact when traffic must follow it link by link (a bandwidth reservation, guaranteed disjointness, or a compliance constraint such as sovereignty), and equal-cost alternatives would let the routers spread traffic off it. A segment whose shortest path is unique stays a uN even when exactness is required.
4. **One carrier, one algorithm.** Every uN and uA in a carrier comes from the same algorithm's block; a path that changes algorithm needs a new carrier.
5. **Where a uA executes.** A uA is processed by the router that owns the link, so it follows that router's uN, or comes first when the link leaves the headend. Consecutive uAs chain without uNs between them.
6. **Protected or unprotected uA.** Each link advertises a uA eligible for local protection and one that is not. DDTE uses the protected uA by default, and the unprotected one when a repair detour could break the constraint the uA enforces: compliance, such as sovereignty, or guaranteed disjointness. Reservations alone use the protected uA, accepting the brief repair window.
7. **Length.** Six uSIDs fit in one carrier. Longer lists go into an SRH, up to the headend's declared maximum SID depth.
8. **Refuse rather than approximate.** A path that does not fit the headend's capabilities (the SID types it can use, its maximum SID depth) is refused with `CAPABILITY_INSUFFICIENT`, or answered with a binding SID if the endpoint's trust tier allows one. When no path satisfies the request, the answer is `NO_PATH`, even if an unconstrained path exists. A path is never shortened or loosened to fit. Missing data is absent, never zero: a link with no measured delay cannot be on a delay-optimised path, and compliance attributes fail closed.
9. **Service and tenant SIDs go last.** A service SID such as a uDT, and any security-group argument, follow the path SIDs at a fixed position. A carrier with no service SID ends with the destination's uN, or with a uA when the last hop is one, and the router that owns the uA decapsulates. IOS XR supports that; on Linux transit routers DDTE checks the owning router's advertised behavior first.
10. **Deterministic ties.** Among equal choices of waypoint or parallel link, DDTE picks the lower node key, then the lower link key, so the same input always gives the same SIDs.

These rules were first written as the encoding rules of `docs/briefs/v0.1.md`, which keeps the same numbering. The [TE scenarios](../lab/datasets/srv6-labs-22/scenarios/README.md) show each rule on two lab networks, case by case, and are the tests that define correct behavior.

## DDTE with the platform

**What the platform adds to DDTE.** Operator-defined attributes, such as sovereignty or carbon footprint, in intent-template constraints; identity providers, tenants and security groups beyond DDTE's mTLS and policy file; measured link utilization for congestion response; a central collection of BGP tables (ipv4 and ipv6 unicast, VPN AFI/SAFIs, etc.) and EPE data for egress engineering or internet and cloud TE. The platform's topology feed can act as another source to augment TE agents. The platform would support additional applications like analytics, capacity planning, and what-if scenario modeling and demand matrix. DDTE uses each through a platform API, and goes without these kinds of services when the platform is absent.

## Phasing

DDTE's part of each stage is in the overview's [phasing table](hld.md#scope-and-phasing). v1.0 is the DDTE core with no platform deployed, for IOS XR headends; v1.1 adds the IS-IS feed for other vendors' routers and the agent conformance suite; v1.2 adds Cilium hosts and SONiC; v2 adds auto-bandwidth and tactical optimization.

## Design documents

- [ddte-registry](design/registry.md): DDTE's central service.
- [Apps and path computation](design/apps.md): the TE agent, intent templates, weighted segment lists, congestion response, auto-bandwidth, and the computation library.
- [Topology and data collection](design/topology.md): the topology model and the TE agent feeds.
- [Endpoint interaction and APIs](design/apis.md): sessions, requests, SR Policies and candidate paths, status codes, the API surfaces.
- [Security and trust](design/security.md): trust tiers, authentication and authorization, data-plane enforcement.
- [Southbound programming](design/southbound.md): the IOS XR programmer and host agents.
- [High availability, scale and deployment](design/deployment.md): failure handling and the deployable units.
