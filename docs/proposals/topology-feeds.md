# Proposal: topology feeds, central collection and direct mode

Status: accepted; its design is in the HLD and `docs/design/topology.md`, and implementation has not started. Scope: how topology reaches the platform and the app agents. It changes the HLD's data collection, versioning and high availability sections, adds two API changes, and is the writeup of roadmap sub-project 1c. It builds on the WP3b Service Layer collector (`docs/proposals/wp3b-slapi-collector.md`) and does not change WP3b part 1.

## Summary

DDTE collects topology in two ways, which produce the same normalized model with the same keys:

- **Central collection, always.** Collectors publish to the bus, and the topology service normalizes, stores and serves snapshots and changes. This is the multi-vendor baseline every deployment has.
- **Direct mode, optional per agent.** An app agent takes topology straight from the network (in v1.0, BGP-LS from two or more route reflectors or SR-PCEs), normalizes it in process with the same adapter code the topology service uses, and builds its in-memory graph from that. Operator attributes still come from the platform.

In v1.0, WAN TE runs in direct mode on IOS XR through the Service Layer subscription (`SLBgplsTopo.SLBgplsTopoNotifStream`). Later versions add direct feeds for other vendors, starting with the IS-IS link-state database over gNMI through gnmic. DDTE does not build its own BGP-LS speaker. Central collection stays multi-vendor, so nothing in DDTE depends on IOS XR.

## Why both

Central collection is required. BMP sends to one collector, so GoBMP is central, and so are full BGP unicast tables and IS-IS LSDB feeds. Operator attributes and telemetry merge with topology somewhere. The GUI, analytics, the persistent topology view and the reservation ledger need one record with history. And BGP-LS is the multi-vendor standard that the topology service already consumes.

Direct mode removes the platform from the path that keeps an agent's topology fresh. An agent in direct mode keeps computing correct paths when the platform, the bus or the database is unavailable, and sees a topology change one hop from the network instead of after collector, bus and topology service. This is the fate-sharing argument of Google's decentralized SDN work: control should depend on as little infrastructure outside the data plane as possible ([Krentsel et al., "A Decentralized SDN Architecture for the WAN", SIGCOMM 2024](https://research.google/pubs/a-decentralized-sdn-architecture-for-the-wan)). Direct mode applies it to topology; DDTE's agents already compute locally and recover from client replay.

## Design

### 1. Adapters are libraries

The topology service already turns each source's raw messages into normalized changes through one adapter interface (WP3a), and the store never learns which source a change came from. The GoBMP adapter and the Service Layer adapter (WP3b part 3) move to packages any component can embed, with no dependency on the store, the bus or the service. The boundary rule stays: Service Layer types never leave the adapter package.

### 2. Source tracking and mark and sweep are shared

A component that holds topology from several sources keeps, per source, the set of elements that source has sent. An element exists while at least one source holds it. On a source's Start marker every element from that source is marked; on its End marker every element it did not re-send is removed from that source's set. A source whose session is lost keeps its elements until a hold-down expires, so a reconnect does not flap the topology. This logic is one package, used by the topology service (closing v0.1 exit item 7) and by direct mode.

When two sources disagree about an attribute of the same element, sources of different kinds follow a configurable priority order: by default the Service Layer feed, then BGP-LS through GoBMP, then the IS-IS link-state database, then an operator topology file. Between sources of the same kind, such as two route reflectors, the most recent update wins, with configuration order breaking ties. Every disagreement is counted as a metric. The hold-down is 30 seconds by default, configurable per kind of source. (Decided by the maintainer, 2026-12-20.)

### 3. The agent's topology feed is an interface

The TE agent's graph builder reads from a feed: an ordered list of sources it consumes as snapshot plus changes.

| Feed | Topology from | Operator attributes from |
| --- | --- | --- |
| Platform (today) | The topology service's snapshot and change stream | Merged into the same stream |
| Direct | Two or more routers, through an embedded adapter | The platform's attribute stream (API change 1) |

Direct mode can list the platform feed as a fallback: when every direct source has been down past its hold-down, the agent switches to the platform feed, and back when a direct source returns. The agent's readiness reports which feed it is on.

An agent in direct mode is ready to answer requests after the first End marker from at least one source. Until then it answers `REASON_DRAINING`, so clients use their next agent.

### 4. Direct feeds

- **Service Layer (IOS XR), v1.0.** The agent opens `SLBgplsTopoNotifStream` to each configured router, using the same client code as `cmd/ddte-collector-slapi`, and passes the messages to the embedded Service Layer adapter. Start and End markers drive mark and sweep per router.
- **IS-IS link-state database over gNMI (any vendor), roadmap.** A gnmic instance beside the agent subscribes to one or two Level 1-2 routers per area and hands updates to the agent, which normalizes them with the same IS-IS adapter as the central feed (roadmap sub-project 1b). DDTE still contains no gNMI client code. The subscription's start is a Start, and its initial sync is the End.
- **Not planned: a BGP-LS speaker in the agent.** Receiving BGP-LS over BGP peering would mean embedding a BGP stack in every agent, and open-source stacks may not cover the full set of SRv6 and Flex-Algo attributes. Direct mode uses the routers' streaming interfaces instead.

### 5. Topology versions in direct mode

Each agent in direct mode has its own sequence of changes. Element keys are identical across agents because they come from protocol identifiers, but sequence numbers are not comparable. Every topology version an agent reports therefore carries a topology epoch: an identifier that changes when the agent restarts or switches feed (API change 2). A `PollUpdates` request whose epoch does not match the answering agent's recomputes every listed path, as it already must after a policy change. Reservations (v1.0) are keyed by link key, never by sequence, so they work across agents in either mode.

### 6. Security

Direct mode gives every agent in it a connection to the routers. The connection is read-only, uses TLS (and client certificates where the router supports them), and its credentials are scoped to the topology subscription. Plaintext follows the dev-mode rule: refused toward a non-loopback address unless explicitly allowed, with a warning at startup. Operators who do not want routers reachable from agent sites use central mode.

### 7. Scale

Each agent in direct mode is one more full-topology subscriber on each router it uses. The router's limits decide how many agents can use direct mode; the agent configuration caps it, and deployments can point agents at SR-PCEs or dedicated BGP-LS speakers instead of the route reflectors. XRd route reflectors scale to thousands of BGP clients, so the working assumption is hundreds of direct agents; a scale test with 128, 256 and 512 agents streaming from XRd route reflectors confirms it (roadmap sub-project 11).

### 8. Observability

Per source: session state, time since the last End marker, messages and elements, mark-and-sweep removals, attribute disagreements. Per agent: active feed, topology epoch, current sequence, and lag behind the newest source.

## API changes

1. **Attribute stream.** A `WatchAttributes` RPC on the platform's internal topology API: a snapshot of operator attribute assignments keyed by element key, then changes, with the same staleness fields as today. Platform-fed agents keep receiving attributes merged into the topology stream.
2. **Topology epoch.** A `topology_epoch` string beside every topology version an agent returns (`PathResult`, `PollUpdates`), and `since_topology_epoch` on `PollUpdatesRequest`.

## HLD changes

- Architecture overview: topology also flows straight from the network to agents in direct mode.
- Data collection: a "Central collection and direct mode" section with the data collection diagram (`docs/images/ddte-data-collection.svg`); separate tables for central topology collection, app topology collection (direct mode) and other data collection; the IS-IS LSDB feed in both topology tables.
- Apps: the app contract allows direct mode.
- Topology and data model, versioning: topology epochs.
- High availability: platform unavailable while agents are in direct mode.
- Prior art: the dSDN paper.
- Open questions: router subscription limits; source priority defaults.

## Phasing

| Step | What | Stage |
| --- | --- | --- |
| 1 | Adapters as libraries; shared source tracking with mark and sweep; topology service uses it | v1.0, with WP3b part 3 |
| 2 | Agent feed interface; platform feed refactored onto it | v1.0 |
| 3 | API changes 1 and 2 | v1.0, reviewed before step 4 |
| 4 | Service Layer direct feed, with platform fallback | v1.0 |
| 5 | IS-IS LSDB direct feed through gnmic beside the agent | After 1b (roadmap sub-project 1b) |

## Acceptance criteria

- The topology service and an agent in direct mode, fed the same Service Layer capture of srv6-labs-22, hold identical graphs, element for element, including operator attributes.
- With two direct sources, stopping one changes nothing in the agent's graph; restarting it with one link missing from its snapshot removes that link only if the other source also lacks it.
- With the platform stopped, an agent in direct mode keeps answering requests, and a link flap in the replay changes its answers; operator attributes go stale by their TTLs and behave as `docs/cel-environment.md` says.
- With every direct source stopped past the hold-down, the agent switches to the platform feed, reports it, and switches back when a source returns.
- A `PollUpdates` request carrying another agent's epoch recomputes every listed path.
- No package outside the adapters, the collector and the direct feed imports `third_party/cisco-service-layer/`.

## Open questions

1. Is `lslib-server` the server behind `SLBgplsTopoNotifStream`, and can an SR-PCE serve it as well as a route reflector? (SR Eng)
2. Should the topology service also support direct-style Service Layer subscriptions without the collector, or always go through the bus? Proposed: always the bus, so the stream is replayable.
