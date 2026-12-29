# DDTE design: Apps and path computation

Part of the project's design. The [overview](../hld.md) sets the goals, principles, phasing and architecture this document works within, and lists the other component designs. It covers both DDTE ([DDTE HLD](../ddte-hld.md)) and the platform ([platform HLD](../platform-hld.md)).

Each use case is an app: a fleet of stateless agents running its own engine on a shared contract and a shared computation library. Apps live in their own repositories and release on their own cadence.

**App contract.** An app takes topology from the network through embedded adapters, or from the platform's snapshots and changes through the platform SDK where its use case needs a central view; calls its own central services (for DDTE, `ddte-registry`) and, when the platform is deployed, the platform's identity, attribute and allocation services; exposes its services through the API gateways using the shared common types; and emits OpenTelemetry. It never reads another app's state directly. 

**Agents.** An agent holds client sessions and computes, close to its clients, in the style of a BGP route reflector. Each client is configured with an ordered list of agents (primary, then backups). Agents cache results per path class, so many endpoints with the same attachment point, destination and intent template share one computation. Session handling and computation can be split into separate tiers later if measurements call for it.

**Weighted segment lists.** A bandwidth-reserved path is strict, so the links it uses are known exactly. When one path lacks the capacity, the agent returns several segment lists for one request, with weights proportional to the bandwidth each carries, and derives the per-link reservation from them (v1.0). The endpoint spreads traffic by weight.

**Colors and intent templates.** A router headend asks for an SR Policy by color. The agent maps the color to an intent template through operator configuration, and a request may override the template's parameters, such as bandwidth, priority and association group. Templates are defined centrally, so every agent applies the same one for a color.

| App | What it does | Stage |
| --- | --- | --- |
| DDTE | Placement (include and avoid, latency bounds, operator attributes), path diversity, guaranteed bandwidth, binding-SID delivery to untrusted endpoints (headends and managed endpoints receive explicit paths); later auto-bandwidth and tactical optimization | v0.1 to v2 |
| MRC | A central MRC service coordinates workloads when they are placed or their membership or the topology changes; an agent on each host or NIC computes that NIC's entropy-value set as SRv6 carriers and programs it | v2 |
| Analytics | Path and topology analytics, the persistent topology view, what-if analysis | v2 |
| Service chain, VPC | Chains of SRv6-aware services with SGTs; path services for VPC-like overlays such as Isovalent Private Networks | Later |

**MRC timescales.** The MRC app works at placement time. Spraying across the carrier set, congestion response and path health stay in the transport, at microsecond timescales. The MRC app never pins flows to paths. Path pinning remains appropriate for other use cases, including front-end data-center TE.

**Congestion response target.** With measured link utilization from the platform's telemetry, DDTE reroutes the highest-priority traffic within 60 seconds of a congestion event, with 15-second telemetry collection and three consecutive samples over threshold before acting. Detection uses 45 seconds of that budget, so telemetry pipeline delay, computation, reservation, the push to the headend and make-before-break programming must fit in about 15 seconds. DDTE triggers on congested links rather than per-policy averages, reroutes in priority order, and protects the control plane with per-policy hold-downs, a cap on changes per cycle and hysteresis. Collection interval and sample count are tunable per deployment.

**Auto-bandwidth.** Auto-bandwidth follows the SRv6 auto-bandwidth draft: the headend measures each SR Policy's traffic as the sum of its segment-list counters, and at the end of each adjustment interval (or early, on overflow or underflow) asks its agent for a new bandwidth within its minimum and maximum. The agent recomputes the segment lists and weights, reserves the change in the bandwidth registry, and returns them; if no more bandwidth is available, the current paths stay. Router headends run this natively where supported. For hosts, the Linux agent implements the headend side in v2. It needs per-segment-list traffic counters, which plain seg6 routes do not provide, so the agent adds them with eBPF or nftables in v1.1, where they also feed Observe. Policies driven by job orchestration can reserve ahead instead (see the bandwidth registry in [ddte-registry](registry.md)).

**Computation library.** Shared code in DDTE's public packages (`pkg/`), which other apps and the platform import:

- **Graph.** An in-memory multi-topology graph with portal edges, built from snapshot plus changes.
- **Constraint engine.** An intent template is a named, operator-defined set of constraints, written as expressions in [CEL](https://github.com/google/cel-go) over registered attributes, replacing fixed constraint fields. When a Flex-Algo already satisfies a template, the engine uses it instead of an explicit path (natural routing first). What an expression can see, and how missing or stale data behaves, is in [Intent templates](intent-templates.md).
- **Solvers.** A Go interface with built-in shortest-path and constrained shortest-path, k-shortest paths, and disjoint pairs (link, node, SRLG) that report the diversity level actually achieved. Heavy global optimizers, such as ILP for auto-bandwidth, run out of process and in batch, never on the request path.
- **Encoders.** The SRv6 uSID encoder produces the shortest segment list that enforces the path on top of IGP or Flex-Algo shortest paths, in uA or uN mode, using one carrier where possible. It respects the endpoint's declared maximum SID depth and returns `CAPABILITY_INSUFFICIENT` rather than truncating. Every carrier it emits matches a layout the fabric policy emitter can enforce.

## Open questions

Design questions for this component. When one is decided, the text above changes to say the answer and the item is removed. Cross-cutting questions are in the [overview](../hld.md#open-questions).

- [ ] **PCEP to the TE agent.** The DDTE draft lets router headends reach their TE agent over PCEP, as a PCC delegating to a stateful PCE (RFC 8231, 8664, 9603), as well as over an API. This design plans a PCEP gateway for v2 (see [Southbound programming](southbound.md)) and pushes to IOS XR headends through the Service Layer API in v1.0. Should the TE agent speak PCEP in v1.0, so IOS XR headends can delegate their SR Policies, including on-demand ones, directly?
- [ ] **Encoding of reserved paths.** The DDTE draft makes bandwidth-reserved paths strict, built from adjacency segments with no ECMP. The brief's encoding rules allow a uN where the shortest path across a segment is unique, which saves SIDs and stays exact while the topology is unchanged. Keep the uN exception, or use adjacency segments only for reserved paths, as the draft does?

**Deferred to the v2 design.**

- [ ] **MRC placement.** Does the MRC app take placement from the scheduler (Slurm, Kubernetes) and allocate only carrier sets and slices, or also solve slice packing? The answer affects only the allocation service's MRC interface.

**Deferred to later releases.**

- [ ] **On-demand policies (ODN).** No IOS XR feature asks a controller for a policy when a headend sees a colored route with none configured, so DDTE does not handle ODN for now. Revisit if such a trigger appears.
