# DDTE design: Platform services

Part of the DDTE design. The [project HLD](../hld.md) sets the goals, principles, phasing and architecture this document works within, and lists the other component designs.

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

**Allocation plans.** A plan describes how one domain's identifier space is structured. A data-center fabric plan can use structured, class-based identifier ranges and power-of-two-aligned slices, because Clos fabrics are symmetric. WANs differ: locators, functions, uA SIDs and Flex-Algo instances are provisioned on the routers by the operator's provisioning system, and DDTE learns them from the topology. DDTE allocates nothing in the WAN in v1. Overlaying a WAN with a new uSID block that DDTE allocates is out of scope for v1; later use cases such as service chains may need DDTE-owned service SIDs. The plan format is still open (see Open questions below).

**Fabric policy emitter.** Where an endpoint that writes its own carriers is outside the network owner's control, each carrier layout an app can issue to it has a matching enforcement rule. The emitter turns allocations into those rules (ingress shape checks and egress checks for fabrics, binding-SID and filter configuration for PEs and gateways) and versions them alongside the allocations that produced them. Single-tenant deployments and operator-managed endpoints need no emitted rules, though an operator can enable them as defense in depth.

## Open questions

Design questions for this component. When one is decided, the text above changes to say the answer and the item is removed. Cross-cutting questions are in the [project HLD](../hld.md#open-questions).

**Deferred to the v2 design.**

- [ ] **Allocation plan format.** How are data-center fabric allocation plans expressed? The plan must import the group-to-SGT mappings v1 takes from operator configuration or ISE, and allocate fabric tenant identifiers from its own range.
