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

## Intent templates

An intent template is the operator's definition of a TE intent: a named set of constraints the TE agent applies when it computes a path. It names the algorithm to compute in (plain IGP routing or a Flex-Algo), and can carry three expressions written in [CEL](https://github.com/google/cel-go): a node filter and a link filter, which remove the routers and links that may not be used, and a cost, which sets the metric to minimise in place of the algorithm's own. It can also list waypoint routers the path must pass through, and mark the path as exact. Expressions see the built-in fields every router and link has, such as IGP and TE metrics, measured delay, bandwidth, SRLGs and affinity, and, when the platform is deployed, the operator's own attributes, such as the countries a link crosses. Missing data is never read as zero: a compliance attribute that is missing excludes the element (fail closed), while an optimisation attribute can be given a default. `ddte-registry` holds the templates and the color map that ties SR Policy colors to them. The fields, variables and rules are in [Intent templates](design/intent-templates.md).

## How a request is served

1. An endpoint, a router headend or a host running an agent, opens an mTLS session with the first reachable TE agent in its list, declares its capabilities once, and replays the paths it has installed.
2. It asks for a path: a destination and an intent template, or, from a router headend, an SR Policy's color and endpoint, which the color map turns into a template. It may ask for bandwidth, a priority and an association group.
3. The agent authorizes the request from its copy of the basic policy, computes a path on its own topology, and, if bandwidth is requested, reserves it in `ddte-registry`, on every link of the path or none.
4. It returns an explicit candidate path: segment lists with weights, a backup, and a lease. The endpoint programs it, or the IOS XR programmer installs it on the headend.
5. The agent pushes a replacement when the topology changes. If the agent fails, the endpoint moves to the next agent in its list and replays, and its paths and reservations carry over.

The details are in [Endpoint interaction and APIs](design/apis.md) and [ddte-registry](design/registry.md).

## How DDTE turns a path into SIDs

A TE agent works in two steps. It first computes a path: it takes the topology of the algorithm the intent template names (plain IGP routing, or a Flex-Algo the routers compute), removes the routers and links the template's filters exclude, and finds the best path by the template's metric. It then encodes that path as the shortest list of uSIDs that makes the routers' ordinary forwarding follow it.

The encoding depends on how routers forward an SRv6 uSID carrier ([RFC 8986](https://www.rfc-editor.org/rfc/rfc8986), [RFC 9800](https://www.rfc-editor.org/rfc/rfc9800)). The carrier is the packet's IPv6 destination address, and its active uSID is the one right after the block:

- **A uN** (End with the NEXT-C-SID flavor) belongs to one router, and the router's locator prefix covering it is advertised in the IGP. Every other router forwards the packet by longest-prefix match on the destination address toward that prefix, which means along its own shortest paths, spread over all of the equal-cost ones. When the packet reaches the router that owns the uN, that router shifts the carrier to the next uSID and forwards again. A uN therefore says "get to this router by your own shortest paths".
- **A uA** (End.X with the NEXT-C-SID flavor) is a local SID: the owning router allocates it from its local block, so the same value means a different link on every router, and only the owning router acts on it. When a uA is the active uSID at its owner, the owner shifts the carrier and sends the packet out of that one link. A uA therefore says "leave through this link".

The encoding rules follow, numbered as the TE scenarios cite them. They apply to uSID carriers in the F3216 format (a 32-bit block, then six 16-bit uSIDs).

1. **Natural routing first.** When the routers' own shortest path, in the requested algorithm, already satisfies the intent, DDTE sends one uN: the destination's, in that algorithm's block. A request that only selects a Flex-Algo is always this case; the routers compute the plane, and DDTE adds nothing explicit. Equal-cost shortest paths are fine here, and the routers share load across them.
2. **The fewest uN waypoints that satisfy the intent.** When the intent (a metric other than the algorithm's, a router to include or avoid, an operator-attribute filter) makes the best path differ from the routers' shortest path, DDTE adds uN waypoints: routers the packet must reach in turn. It uses the fewest that make every stretch between consecutive waypoints satisfy the intent when the routers forward along their own shortest paths. A stretch only qualifies if all of its equal-cost shortest paths satisfy the intent, because the routers may use any of them.
3. **A uA only where no uN can do the job.** Some hops cannot be reached by any choice of uN waypoints, because a uN only ever produces the routers' own shortest paths. DDTE uses a uA for a hop in three cases:
   - **The hop is not the routers' shortest way between its two ends.** For example, routers A and B are joined by a direct link of cost 100, and A also reaches B through router C at cost 15. If the intent excludes C, the path must take the direct link, but a uN for B, active at A, would still be forwarded through C. Only A's uA for the direct link makes the packet take it.
   - **The hop is one of several parallel links between two routers, and the intent needs that particular link.** With equal-cost parallel links, a uN spreads traffic over all of them by ECMP hashing, which is fine unless the intent rules one out (say it crosses a disallowed country) or needs one specific link (a bandwidth reservation sits on one link). With parallel links of different cost, routers use only the cheapest, so a uN can never reach a costlier one the intent requires. In each case DDTE names the right link with its uA.
   - **The path must be exact, and the routers could spread traffic off it.** A path is exact when traffic must follow it link by link: under a bandwidth reservation, guaranteed disjointness, or a compliance constraint such as sovereignty. If a stretch between two waypoints has several equal-cost shortest paths, ECMP would send some traffic along ones that are not the computed path, so DDTE pins the stretch with uAs. If the stretch has only one shortest path, a uN already sends all traffic along it, and DDTE keeps the uN. (Whether reserved paths should use only uAs, as the DDTE draft does, is an open question in [Apps and path computation](design/apps.md).)
4. **One carrier, one algorithm.** Every uN and uA in a carrier comes from the same algorithm's block; a path that changes algorithm needs a new carrier.
5. **Placing a uA in the list.** Only its owner acts on a uA, so the uA must become the active uSID exactly when the packet is at the router that owns the link. Any of three positions does that: right after the owner's uN, which brings the packet to the owner, where it shifts to the uA and executes it; first in the list, when the headend itself owns the link; or right after another uA whose link ends at the owner, since after a uA the packet is at the far end of that link with the next uSID active. The third is how consecutive forced hops chain without a uN between them.
6. **Protected or unprotected uA.** Each router allocates two uAs per adjacency, and per algorithm, from its local block, and advertises both in IS-IS, and so in BGP-LS: one eligible for local protection by TI-LFA (the End.X SID's B flag, [RFC 9352](https://www.rfc-editor.org/rfc/rfc9352)) and one not. DDTE uses the protected uA by default, and the unprotected one when a repair detour could break the constraint the uA enforces: compliance, such as sovereignty, or guaranteed disjointness. Reservations alone use the protected uA, accepting the brief repair window.
7. **Length.** Six uSIDs fit in one carrier. Longer lists go into an SRH, up to the headend's declared maximum SID depth.
8. **Refuse rather than approximate.** A path that does not fit the headend's capabilities (the SID types it can use, its maximum SID depth) is refused with `CAPABILITY_INSUFFICIENT`, or answered with a binding SID if the endpoint's trust tier allows one. When no path satisfies the intent, the answer is `NO_PATH`, even if an unconstrained path exists. A path is never shortened or loosened to fit. Missing data is absent, never zero: a link with no measured delay cannot be on a delay-optimised path, and compliance attributes fail closed.
9. **How the list ends.** With no service SID, the list ends with the destination's uN, or with a uA when the last hop is one, in which case the router that owns the uA decapsulates the packet and forwards the inner packet out of that link. IOS XR supports that; on Linux transit routers DDTE checks the owning router's advertised behavior first. A service SID, such as a uDT that delivers the packet into a VRF at the egress router, and any security-group argument come after the uSIDs that steer the path, at the end of the list.
10. **Deterministic ties.** Among equal choices of waypoint or parallel link, DDTE picks the lower node key, then the lower link key, so the same input always gives the same SIDs.

These rules were first written as the encoding rules of the v0.1 brief (now in `docs/archive/briefs/v0.1.md`), with the same numbering. The [TE scenarios](../lab/datasets/srv6-labs-22/scenarios/README.md) show each rule on two lab networks, case by case, and are the tests that define correct behavior.

## DDTE with the platform

**What the platform adds to DDTE.** Operator-defined attributes, such as sovereignty or carbon footprint, in intent-template constraints; identity providers, tenants and security groups beyond DDTE's mTLS and policy file; measured link utilization for congestion response; a central collection of BGP tables (ipv4 and ipv6 unicast, VPN AFI/SAFIs, etc.) and EPE data for egress engineering or internet and cloud TE. The platform's topology feed can act as another source to augment TE agents. The platform would support additional applications like analytics, capacity planning, and what-if scenario modeling and demand matrix. DDTE uses each through a platform API, and goes without these kinds of services when the platform is absent.

## Phasing

DDTE's part of each stage is in the overview's [phasing table](hld.md#scope-and-phasing). v1.0 is the DDTE core with no platform deployed, for IOS XR headends; v1.1 adds the IS-IS feed for other vendors' routers and the agent conformance suite; v1.2 adds Cilium hosts and SONiC; v2 adds auto-bandwidth and tactical optimization.

## Design documents

- [ddte-registry](design/registry.md): DDTE's central service.
- [Intent templates](design/intent-templates.md): what a template can express, its CEL environment, and missing and stale data.
- [Apps and path computation](design/apps.md): the TE agent, intent templates, weighted segment lists, congestion response, auto-bandwidth, and the computation library.
- [Topology and data collection](design/topology.md): the topology model and the TE agent feeds.
- [Endpoint interaction and APIs](design/apis.md): sessions, requests, SR Policies and candidate paths, status codes, the API surfaces.
- [Security and trust](design/security.md): trust tiers, authentication and authorization, data-plane enforcement.
- [Southbound programming](design/southbound.md): the IOS XR programmer and host agents.
- [High availability, scale and deployment](design/deployment.md): failure handling and the deployable units.
