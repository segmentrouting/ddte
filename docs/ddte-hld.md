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
