# Platform high-level design

Dec 28, 2026 · @Bruce McDougall · Draft 0.3

The platform is an infrastructure platform for building SDN applications independent of their use case, including the apps that provide OPEN's Observe and Plan functions. DDTE uses it when it is present and never depends on it. This document describes the platform. The [overview](hld.md) covers OPEN, DDTE, and the goals, principles, phasing and architecture the platform shares with DDTE; the component designs in `docs/design/` hold the detail. The platform's name is still to be chosen.

## Purpose

The platform carries the extensibility that motivated [Jalapeno](https://github.com/cisco-open/jalapeno): new apps, data sources and attributes plug into a shared data platform without changing its core. It provides central collection, a multi-source topology record, operator attributes, identity and trust tiers, telemetry and analytics, and later the MRC app, for any app that needs them. DDTE is one such app; others, such as MRC, service chaining and VPC augmentation, depend on the platform more, since their use cases need a central view.

## Components

| Component | What it does | Stage | Design |
| --- | --- | --- | --- |
| Central topology collection | BMP through GoBMP into NATS JetStream: BGP-LS and every BGP AFI/SAFI, including the full BGP tables too heavy to send to every agent; operator topology files for networks with no topology feed | v0.1; files v1.1 | [Topology and data collection](design/topology.md) |
| Topology service and graph store | The central topology record: normalizes and stores what the collectors send, serves snapshots and changes, and publishes the attribute stream; Postgres, with the Apache AGE graph from v1.1 | v0.1 | [Topology and data collection](design/topology.md), [Platform services](design/platform-services.md) |
| Attribute registry and enrichers | Operator-defined attributes, such as sovereignty or carbon, on nodes and links, set through the operator API or by enricher plugins | v0.1; enrichers v1.1 | [Topology and data collection](design/topology.md), [Observe and Plan](design/observe-plan.md) |
| Identity and policy | Identity providers, tenants, trust tiers and security groups, extending DDTE's basic policy | v1.1 | [Platform services](design/platform-services.md), [Security and trust](design/security.md) |
| Telemetry pipeline | gNMI through Telegraf into VictoriaMetrics, traffic demand and path verification | v1.1 | [Observe and Plan](design/observe-plan.md) |
| Analytics and what-if | The persistent topology view, path analytics, the demand matrix and what-if analysis | v2 | [Observe and Plan](design/observe-plan.md), [Apps and path computation](design/apps.md) |
| Allocation service and fabric policy emitter | Tenant slices and carrier sets in data-center fabrics, and the enforcement rules for them | v2 | [Platform services](design/platform-services.md) |
| Apps it hosts | MRC, with a central service and an agent per host or NIC; later service chains and VPC augmentation | v2 and later | [Apps and path computation](design/apps.md) |

## Observe and Plan

The platform provides OPEN's Observe and Plan functions.

- **OPEN** ([draft-clad-srv6ops-open](https://datatracker.ietf.org/doc/draft-clad-srv6ops-open/)), Observe, Plan, and Engineer SRv6 Networks, is a framework of three functions. *Observe* uses data-plane counters and probes: every node counts traffic toward each locator prefix, every headend counts traffic per segment list, and STAMP measures delay, loss and liveness per ECMP path. *Plan* runs capacity planning and planned maintenance as what-if analysis on the demand matrix, which the Deterministic Demand Matrix draft ([draft-williams-srv6ops-srv6-ddm](https://datatracker.ietf.org/doc/draft-williams-srv6ops-srv6-ddm/)) computes from those counters. *Engineer* keeps most traffic on IGP shortest paths, uses Flex-Algo and SR Policies for specific requirements, handles congestion with tactical TE and auto-bandwidth ([draft-venkateswaran-spring-srv6-autobw](https://datatracker.ietf.org/doc/draft-venkateswaran-spring-srv6-autobw/)), and computes SR Policy paths with decentralized TE agents.

| Draft term | Where it is designed | Stage |
| --- | --- | --- |
| Observe | The platform's collectors, topology service and telemetry pipeline: [Topology and data collection](design/topology.md), [Observe and Plan](design/observe-plan.md) | v0.1, v1.1 |
| Plan | The platform's analytics app, demand matrix and what-if, with counters collected from v1.0: [Observe and Plan](design/observe-plan.md) | v2 |

## How apps use the platform

An app takes topology from the network through embedded adapters, or from the platform's snapshots and changes through the platform SDK where its use case needs a central view; calls the platform's identity, attribute and allocation services when it needs them; and exposes its services through the API gateways, using the shared common types. Apps never use each other's internals. The app contract is in [Apps and path computation](design/apps.md). What DDTE in particular gains from the platform is in the [DDTE HLD](ddte-hld.md#ddte-with-the-platform).

## Phasing

The platform's part of each stage is in the overview's [phasing table](hld.md#scope-and-phasing). v1.0 brings topology recovery for the central BMP feed and GoBMP's NATS security; v1.1 telemetry, enrichers, identity providers and tenants, the AGE graph and operator topology files; v1.2 read-only MCP; v2 the MRC and analytics apps, the allocation service and the fabric policy emitter.

## Repository

The platform lives in this repository for now, behind the boundary described in the overview's [Codebase and community](hld.md#codebase-and-community) section. It moves to its own repository once the v1.0 DDTE core runs without it; that repository imports DDTE's modules, never the reverse.

## Design documents

- [Platform services](design/platform-services.md): the topology service, identity and policy, the allocation service and the fabric policy emitter.
- [Topology and data collection](design/topology.md): the topology model and the platform's central collection.
- [Observe and Plan](design/observe-plan.md): telemetry, demand, path verification, analytics and what-if.
- [Apps and path computation](design/apps.md): the app contract, MRC and analytics.
- [Security and trust](design/security.md): identity providers, tenants and security groups.
- [High availability, scale and deployment](design/deployment.md): the platform's chart and failure handling.
