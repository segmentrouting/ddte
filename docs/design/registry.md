# DDTE design: ddte-registry

Part of the DDTE design. The [project HLD](../hld.md) sets the goals, principles, phasing and architecture this document works within, and lists the other component designs.

`ddte-registry` is DDTE's one central service. It holds the small durable state that TE agents share and that the DDTE draft keeps central, and nothing else: no paths and no computation, and of the topology only each link's reservable capacity. It runs without the platform. Its state lives in its own Postgres database, which replicates synchronously to a standby.

| Part | Responsibility | Durable state | Stage |
| --- | --- | --- | --- |
| Bandwidth registry | Tracks reservable bandwidth per link and priority, and grants reservations atomically across every link of a path | Reservations, priorities | v1.0 |
| Group registry | Designates one TE agent per association group of related requests from different clients, so disjoint or co-routed paths are computed together; the first agent to ask becomes the designated TE agent if none is, and other agents relay requests to it | Designated TE agent per association group | v1.0 |
| Intent templates and the color map | Holds the operator's intent templates and the mapping from SR Policy color to template, and serves them to every TE agent, so every agent applies the same template for a color, as the draft requires | Templates, color map | v1.0 |
| Basic policy | Maps identities, taken from mTLS certificates, to the intent templates they may use and to their trust tier. With the platform, the identity and policy service adds identity providers, tenants and security groups | Policy file | v1.0 |

**Bandwidth registry.** A reservation either succeeds on every link of the path or fails on all of them, in one database transaction, so there are no partial reservations to roll back. Priorities allow preemption, with notice to the affected holders. A reservation can be resized atomically on every link of its path, and a make-before-break move does not charge links shared by the old and new paths twice. Following the DDTE draft, the registry works on links and amounts: a request lists the bandwidth per link and priority (0 highest, 7 lowest), and the registry never sees segment lists, weights or intents. A refusal names the links that lack capacity and their available bandwidth, so the agent can recompute, and available bandwidth per link and priority is pushed to agents by subscription. A reservation belongs to the headend's SR Policy, not to the agent that made it: when a headend moves to another agent and replays its paths, the new agent keeps the still-valid paths and their reservations. Reservations are released when the headend does not return within a configurable time; losing the connection between an agent and the registry releases nothing. For router headends a reservation is per SR Policy; for many hosts in one path class, the agent may hold one reservation for the class.

Three design requirements apply to the v1.0 bandwidth registry:

- **Scheduled reservations.** A reservation has a start time and an optional end time, so an orchestrator (Slurm, Kubernetes) can book bandwidth ahead for an AI job that knows when and how much it will send between sites. The schema carries time from the first version, even if v1.0 admits only immediate reservations.
- **Admit-only requests.** Besides reservations an agent computes, a host may select its own paths and reserve their bandwidth directly at the registry, as the DDTE draft's second host mode describes; both kinds are accounted in the same registry.
- **Partitioning.** One registry instance can serve the network, or instances can be partitioned by region, with a cross-region reservation granted by every instance involved or by none. Each instance replicates synchronously to a standby.

**Reservations and measured traffic.** Following the DDTE draft, the bandwidth registry admits reservations against each link's reservable capacity, as RSVP-TE admission control does, not against measured utilization, so DDTE needs no telemetry database. Reservable capacity is the bandwidth the operator sets aside for reserved traffic on a link, advertised in BGP-LS as the link's maximum reservable bandwidth ([RFC 9552](https://www.rfc-editor.org/rfc/rfc9552)); the rest of the link carries traffic on natural routing. Measured traffic enters DDTE through auto-bandwidth: each headend counts its own SR Policies' traffic and resizes their reservations, so reservations follow what the policies actually send. Network-wide measured utilization comes with the platform's telemetry, where it drives congestion response and tactical optimization, and could later adjust reservable capacity to the measured load of unreserved traffic.

**Availability.** Losing `ddte-registry` releases nothing. TE agents keep serving the paths they hold and the requests that need no new reservation; requests that need one wait, or are refused, until the registry returns. After a failover, agents refresh, which re-requests anything lost in the replication window; after total storage loss, refreshes rebuild the bandwidth registry with priority arbitration.

**Operator access.** Operators manage intent templates and the color map, and view reservations and association groups, through `ddtectl` and the registry's part of the operator API.

## Open questions

Design questions for this component. When one is decided, the text above changes to say the answer and the item is removed. Cross-cutting questions are in the [project HLD](../hld.md#open-questions).

- [ ] **Where the registry learns link capacity.** The registry admits against each link's reservable capacity but computes nothing on topology. It could take link capacities from the same feeds as the TE agents, through the same adapters, keeping only link keys and bandwidth attributes; agents could report capacities with each request, the registry keeping the most recent; or the operator could configure them. The first keeps one source of truth and works without the platform.
