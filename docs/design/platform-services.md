# DDTE design: Platform services

Part of the project's design. The [overview](../hld.md) sets the goals, principles, phasing and architecture this document works within, and lists the other component designs. It covers the platform ([platform HLD](../platform-hld.md)).

Four platform services sit between collection and the apps. All of their durable state lives in the platform's Postgres database, and none of them is on the per-request computation path except identity checks. DDTE does not need any of them: its own central service is [ddte-registry](registry.md).

| Service | Responsibility | Durable state | Stage |
| --- | --- | --- | --- |
| Topology service | The central topology record and feed: consumes collector messages, writes the graph store, publishes versioned changes and the attribute stream, serves snapshots. DDTE's TE agents take topology from the network and can use this feed as one more source; agents of apps that need a central view build their graphs from it | Graph layers, attribute registry | v0.1 |
| Identity and policy | Authenticates callers through identity-provider plugins; maps each identity to a tenant, trust tier, security groups (SGTs) and the intent templates it may use; denies out-of-policy requests | Tenants, bindings, operator policy, audit log | v0.1 (dev mode), v1.1 |
| Allocation service | Allocates the identifiers DDTE owns, under per-domain allocation plans: in v2, tenant slices and carrier sets in data-center fabrics | Allocation plans and allocations | v2 |
| Fabric policy emitter | Generates data-plane enforcement rules from allocations and trust tiers and hands them to southbound programmers | Emitted rule sets and their versions | v2 |

**Allocation plans.** A plan describes how one domain's identifier space is structured. A data-center fabric plan can use structured, class-based identifier ranges and power-of-two-aligned slices, because Clos fabrics are symmetric. WANs differ: locators, functions, uA SIDs and Flex-Algo instances are provisioned on the routers by the operator's provisioning system, and DDTE learns them from the topology. DDTE allocates nothing in the WAN in v1. Overlaying a WAN with a new uSID block that DDTE allocates is out of scope for v1; later use cases such as service chains may need DDTE-owned service SIDs. The plan format is still open (see Open questions below).

**Fabric policy emitter.** Where an endpoint that writes its own carriers is outside the network owner's control, each carrier layout an app can issue to it has a matching enforcement rule. The emitter turns allocations into those rules (ingress shape checks and egress checks for fabrics, binding-SID and filter configuration for PEs and gateways) and versions them alongside the allocations that produced them. Single-tenant deployments and operator-managed endpoints need no emitted rules, though an operator can enable them as defense in depth.

## Open questions

Design questions for this component. When one is decided, the text above changes to say the answer and the item is removed. Cross-cutting questions are in the [overview](../hld.md#open-questions).

**Deferred to the v2 design.**

- [ ] **Allocation plan format.** How are data-center fabric allocation plans expressed? The plan must import the security-group-to-SGT mappings v1 takes from operator configuration or ISE, and allocate fabric tenant identifiers from its own range.
