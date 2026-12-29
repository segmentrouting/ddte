# Proposal: TE agent topology feeds

Status: accepted; its design is in the HLD and `docs/design/topology.md`, and implementation has not started. Scope: how topology reaches DDTE's TE agents. It is the writeup of the feed interface in roadmap sub-project 1a and of the topology epoch API change; the feeds themselves are sub-projects 1a (Service Layer), 1b (IS-IS over gNMI) and 24 (recorded). It replaces the earlier proposal of central collection plus an optional direct mode ("1c"): TE agent feeds are the only mode, and the platform's central collection is a separate path that serves the platform. It builds on the Service Layer capture tool (`docs/archive/proposals/wp3b-slapi-collector.md`).

## Summary

Each TE agent takes topology straight from the network, normalizes it in process with an adapter, and builds its in-memory graph from it. Nothing central stands between the network and a TE agent, and DDTE needs no platform service to start, compute, reserve or program. In v1.0 the feed is the Service Layer subscription (`SLBgplsTopo.SLBgplsTopoNotifStream`) to two or more IOS XR route reflectors or SR-PCEs. For other vendors the agent subscribes to the IS-IS link-state database over gNMI with gnmic beside it (v1.1). For labs, CI and research it reads a recorded feed from a file. When DDTE runs with the platform, the platform's topology feed is one more source for the agent. DDTE does not build its own BGP-LS speaker.

The platform collects topology separately, with BMP through GoBMP into its own record (`docs/archive/proposals/topology-recovery.md`). The two paths produce the same model with the same keys.

## Why agent feeds

An agent that takes topology from the network keeps computing correct paths when the platform, the bus or any database is unavailable, and sees a topology change one hop from the network instead of after a collector, a bus and a service. This is the fate-sharing argument of Google's decentralized SDN work: control should depend on as little infrastructure outside the data plane as possible ([Krentsel et al., "A Decentralized SDN Architecture for the WAN", SIGCOMM 2024](https://research.google/pubs/a-decentralized-sdn-architecture-for-the-wan)). DDTE's agents already compute locally and recover from client replay.

## Design

### 1. Adapters are libraries

An adapter turns one source's raw messages into normalized changes through one interface, and nothing downstream learns which source a change came from. The Service Layer adapter, the IS-IS adapter and the GoBMP adapter live in packages any component can embed, with no dependency on the platform's store, the bus or the topology service, so the TE agent never imports a platform package. Service Layer types never leave the adapter package.

### 2. Source tracking and mark and sweep are shared

A component that holds topology from several sources keeps, per source, the set of elements that source has sent. An element exists while at least one source holds it. On a source's Start marker every element from that source is marked; on its End marker every element it did not re-send is removed from that source's set. A source whose session is lost keeps its elements until a hold-down expires, so a reconnect does not flap the topology. This logic is one package, used by the TE agent and by the platform's topology service.

When two sources disagree about an attribute of the same element, sources of different kinds follow a configurable priority order: by default, in a TE agent, the Service Layer feed, then the IS-IS link-state database, then the platform's topology feed; in the platform, BMP through GoBMP, then an operator topology file. Between sources of the same kind, such as two route reflectors, the most recent update wins, with configuration order breaking ties. Every disagreement is counted as a metric. The hold-down is 30 seconds by default, configurable per kind of source. (Decided by the maintainer, 2026-12-20.)

### 3. The agent's topology feed is an interface

The TE agent's graph builder reads from a feed: an ordered list of sources it consumes as snapshot plus changes.

| Feed | Topology from | Operator attributes from |
| --- | --- | --- |
| Service Layer (v1.0) | Two or more IOS XR route reflectors or SR-PCEs, through the embedded Service Layer adapter | None; DDTE has no operator attributes alone. With the platform, its attribute stream |
| IS-IS over gNMI (v1.1) | One or two Level 1-2 routers per area, through gnmic beside the agent and the IS-IS adapter | As above |
| Recorded (v1.0) | A Service Layer capture or a generator dataset read from a file | As above |
| The platform's topology feed (v0.1, with the platform) | The topology service's snapshot and change stream | Merged into the same stream |

The platform's feed is optional: an agent listing it as a fallback switches to it when every other source has been down past its hold-down, and back when one returns. The agent's readiness reports which feed it is on. An agent is ready to answer requests after the first End marker from at least one source. Until then it answers `REASON_DRAINING`, so clients use their next agent.

### 4. Feeds

- **Service Layer (IOS XR), v1.0.** The agent opens `SLBgplsTopoNotifStream` to each configured router and passes the messages to the embedded Service Layer adapter. Start and End markers drive mark and sweep per router. The client code is shared with `cmd/ddte-collector-slapi`, which records the same stream into datasets.
- **IS-IS link-state database over gNMI (any vendor), v1.1.** A gnmic instance beside the agent subscribes to one or two Level 1-2 routers per area and hands updates to the agent, which normalizes them with the IS-IS adapter. DDTE contains no gNMI client code. The subscription's start is a Start, and its initial sync is the End. Each vendor's coverage is confirmed from a capture before its mapping is written.
- **Recorded, v1.0.** The agent reads a capture or dataset from a file (`docs/proposals/recorded-feed.md`).
- **Not planned: a BGP-LS speaker in the agent.** Receiving BGP-LS over BGP peering would mean embedding a BGP stack in every agent, and open-source stacks may not cover the full set of SRv6 and Flex-Algo attributes.

### 5. Topology versions

Each TE agent has its own sequence of changes. Element keys are identical across agents because they come from protocol identifiers, but sequence numbers are not comparable. Every topology version an agent reports therefore carries a topology epoch: an identifier that changes when the agent restarts or switches feed (API change 2). A `PollUpdates` request whose epoch does not match the answering agent's recomputes every listed path, as it already must after a policy change. Reservations (v1.0) are keyed by link key, never by sequence, so they work across agents on any feed.

### 6. Security

Each agent has a connection to its routers. The connection is read-only, uses TLS (and client certificates where the router supports them), and its credentials are scoped to the topology subscription. Plaintext follows the dev-mode rule: refused toward a non-loopback address unless explicitly allowed, with a warning at startup. Operators who do not want routers reachable from agent sites can run the platform's topology feed as the agents' source.

### 7. Scale

Each agent is one more full-topology subscriber on each router it uses. The router's limits decide how many agents it can feed; the agent configuration caps it, and deployments can point agents at SR-PCEs or dedicated BGP-LS speakers instead of the route reflectors. XRd route reflectors scale to thousands of BGP clients, so the working assumption is hundreds of agents; a scale test with 128, 256 and 512 agents streaming from XRd route reflectors confirms it (roadmap sub-project 11).

### 8. Observability

Per source: session state, time since the last End marker, messages and elements, mark-and-sweep removals, attribute disagreements. Per agent: active feed, topology epoch, current sequence, and lag behind the newest source.

## API changes

1. **Attribute stream (with the platform).** A `WatchAttributes` RPC on the platform's internal topology API: a snapshot of operator attribute assignments keyed by element key, then changes, with the same staleness fields as today. Agents on the platform's topology feed keep receiving attributes merged into the topology stream. DDTE without the platform has no attribute stream.
2. **Topology epoch.** A `topology_epoch` string beside every topology version an agent returns (`PathResult`, `PollUpdates`), and `since_topology_epoch` on `PollUpdatesRequest`.

## Phasing

| Step | What | Release |
| --- | --- | --- |
| 1 | Adapters as libraries; shared source tracking with mark and sweep | v1.0, with 1a |
| 2 | Agent feed interface; the platform feed refactored onto it | v1.0 |
| 3 | The topology epoch API change, reviewed before step 4 | v1.0 |
| 4 | Service Layer feed in the agent; the recorded feed | v1.0 |
| 5 | IS-IS over gNMI feed through gnmic beside the agent | v1.1 (sub-project 1b) |

## Acceptance criteria

- A TE agent fed the recorded Service Layer capture of srv6-labs-22 and the platform's topology service fed the same capture hold identical graphs, element for element.
- With two Service Layer sources, stopping one changes nothing in the agent's graph; restarting it with one link missing from its snapshot removes that link only if the other source also lacks it.
- With no platform, no bus and no database running, an agent keeps answering requests, and a link flap in the recording changes its answers.
- With every source stopped past the hold-down, an agent that lists the platform feed switches to it, reports it, and switches back when a source returns.
- A `PollUpdates` request carrying another agent's epoch recomputes every listed path.
- No package outside the adapters, the capture tool and the agent's Service Layer feed imports `third_party/cisco-service-layer/`, and no DDTE package imports a platform package.

## Open questions

1. Is `lslib-server` the server behind `SLBgplsTopoNotifStream`, and can an SR-PCE serve it as well as a route reflector? (SR Eng)
