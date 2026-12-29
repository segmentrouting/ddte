# DDTE design: Endpoint interaction and APIs

Part of the project's design. The [overview](../hld.md) sets the goals, principles, phasing and architecture this document works within, and lists the other component designs. It covers both DDTE ([DDTE HLD](../ddte-hld.md)) and the platform ([platform HLD](../platform-hld.md)).

## Endpoint interaction model

An endpoint holds a long-lived session with a regional agent, receives leased instructions with a precomputed backup, and replays what it has programmed whenever it reconnects. The model works the way a navigation app does: detection is local, the server is asked for a new route when needed, and the route is refreshed periodically.

**Session lifecycle**

1. **Connect.** The endpoint opens an mTLS session to the first reachable agent in its ordered list and presents its identity.
2. **Declare capabilities, once.** Maximum SID depth, supported encapsulations (single carrier only, reduced encapsulation, full SRH), uSID format and mode (uA or uN), programming target, and probe support. Requests never repeat these.
3. **Replay.** The endpoint sends the instructions and leases it has programmed, with their path IDs. The agent keeps those still valid, reconfirms their reservations, and recomputes only the rest. This is how agents rebuild state after a restart or failover without synchronizing with each other.
4. **Request.** A single-destination request or an association group request (below).
5. **Receive.** Instructions, a lease, a disjoint backup and metadata.
6. **Renew.** Jittered lease renewals double as liveness checks and demand reports.
7. **Update.** The agent pushes replacement instructions on the session when a path becomes invalid or a better one is available.
8. **Complete.** The endpoint releases its leases, with an optional graceful drain; every release carries a reason code.

If a session drops, the agent marks its state stale and starts a cleanup timer; reservations are released only when the timer expires. If an endpoint can reach no agent for a long period, a state timeout applies: it falls back to natural routing, or drops traffic for intent templates that must fail closed.

**Request shapes**

| Shape | Used by | Contents |
| --- | --- | --- |
| Single destination | DDTE, general endpoints | A destination (an address, a prefix, or a service name such as an LLM endpoint or a DNS name routed through a SASE gateway) and an intent template name; or, from a router headend, an SR Policy's color (non-zero) and endpoint (an address, or null for color-only steering, as RFC 9256 allows), which the color map turns into a template. Optional bandwidth with setup and hold priorities, optional security group (SGT) where policy allows, optional association group (an association type, such as disjoint or co-routed, and an ID shared with other headends' requests); tenant comes from identity, never from the request |
| Association group (workload) | MRC, disjoint or co-routed sets | Workload ID, member endpoints, diversity and sharing requirements, lease duration; the group registry treats it as one association group |

**Association groups.** An association group arrives whole, in one association group request from a caller that knows every member, such as an MRC orchestrator, or is built from single-destination requests from different headends that carry the same association, as in PCEP associations ([RFC 8697](https://www.rfc-editor.org/rfc/rfc8697)) and the DDTE draft. Either way, the group registry designates one TE agent for the group, and the other agents relay their members' requests to it over an agent-internal API, not the Endpoint API (v1.0).

**SR Policies and candidate paths.** For a router headend, a result is an explicit candidate path of the SR Policy identified by headend, color and endpoint ([RFC 9256](https://www.rfc-editor.org/rfc/rfc9256)): its segment lists with their weights, a preference, and a candidate-path identity ([RFC 9862](https://www.rfc-editor.org/rfc/rfc9862)) whose originator, an AS number and an address, names the DDTE instance and whose discriminator stays the same when the headend moves to another agent, so a new agent's path replaces the old candidate path rather than adding a second one. Its protocol origin carries RFC 9256's values (PCEP 10, BGP SR Policy 20, configuration 30) and one DDTE value, `APPLICATION`, for paths DDTE programs through the Service Layer API; `APPLICATION` is not a value in RFC 9256's registry, and a PCEP or BGP front end maps to 10 or 20. The headend reports each candidate path's state (active, backup, inactive or invalid) when it replays, and reservations follow that state (see [ddte-registry](registry.md)). The backup is a second candidate path with a lower preference. A request may name the policy and the candidate path, and carry a computation priority (RFC 9256's 0 to 255, lower first), which orders the agent's recomputation after a topology change; it is separate from the reservation's setup and hold priorities. Weights follow RFC 9256: a segment list's weight is at least 1, and an unset weight means 1. When one path lacks the capacity, the agent returns several segment lists with weights proportional to the bandwidth each carries, and the endpoint spreads flows by weight. A binding SID belongs to a candidate path: the headend or PE allocates it, so the agent returns it to a tier-2 endpoint once its programmer reports it, waiting a bounded time and failing with `PROGRAMMING_FAILED`, the reservation released, if the report does not arrive; tier-2 binding SIDs use RFC 9256's drop-upon-invalid behavior, so traffic sent to the binding SID of an invalid policy is dropped rather than falling back to natural routing. Steering traffic onto a policy, by color or otherwise, stays on the headend. Composite candidate paths are out of scope.

**Admit-only requests.** A host that selects its own paths sends their segment lists and a bandwidth to its agent, which resolves them to links, reserves them in `ddte-registry` and returns a lease (v1.0).

**Response contents.** Every result carries a path ID, the topology version used, the lease and its renewal deadline, programming-ready instructions (outer destination address, encapsulation flavor, SRH bytes when one is needed; several segment lists with weights where one path lacks the capacity), the bandwidth reserved, the backup instruction, a metric summary (delay, IGP metric, hop count) and the diversity level achieved. Results can be returned in factored form: a set of path halves, a set of destination halves and a join rule the endpoint applies at send time, so a host with 1,024 peers and 256 paths stores 1,280 entries instead of 262,144. Tier-1 endpoints may also receive, for their own paths, each segment's type and node or adjacency identifier ([RFC 8664](https://www.rfc-editor.org/rfc/rfc8664), with SID structure per [RFC 9603](https://www.rfc-editor.org/rfc/rfc9603)), and marks on EPE peer SIDs and other domains' binding SIDs (see [Security and trust](security.md)). For MRC, each destination gets a carrier set rather than a single path.

**Status codes.** Typed gRPC details: `OUT_OF_POLICY`, `CAPABILITY_INSUFFICIENT`, `NO_PATH`, `RESERVATION_FAILED`, `PREEMPTED`, `PROGRAMMING_FAILED`, `DRAINING`, `LEASE_EXPIRED`, `TOPOLOGY_CHANGED`, `INVALID_REQUEST`, `RESOURCE_EXHAUSTED` and `UNIMPLEMENTED`. A refusal for lack of bandwidth says how much the agent could reserve, never which links lack it.

**Notification at scale.** Agents keep an index from each link, node and SID to the path classes that use it. On a change, each agent recomputes the affected classes on its own topology and pushes the new instructions to the sessions that hold them; TE agents need no bus for this. Work is proportional to affected classes, not endpoints. Endpoints that cannot hold a stream poll with a version token.

**Failure timescales.** Network fast reroute (TI-LFA) protects transit failures in sub-second time. The endpoint's backup instruction, with optional endpoint probes, covers failures the endpoint detects. DDTE re-optimizes within seconds.

**Avoiding herding.** For utilization-sensitive intent templates, an agent hands out paths from a weighted set of near-equal candidates instead of sending every endpoint to the single best path. Most requests never involve bandwidth, because natural routing carries most traffic.

**State size.** Current leases are small: at roughly 256 bytes each (an estimate), 10 million leases is about 2.5 GB across shards. History is what grows large, and it stays in the bulk path.

## API surfaces

DDTE exposes three API surfaces with different callers, authentication, volume and stability rules. Each app defines its own services, but all apps share one vocabulary of common types, and one gateway per surface presents them as a single API.

| Surface | Callers | Authentication | Volume | Stability |
| --- | --- | --- | --- | --- |
| Endpoint API | Headends, hosts, pods, CPEs, gateways | mTLS with workload or device identity; rate-limited per identity | Very high | Highest: small and frozen early |
| Operator API | Operators, UIs, automation, MCP clients; also accepts operator-supplied topology files | OIDC with role-based access | Low | Evolves faster, versioned |
| Internal API | Platform services, apps, collectors | mTLS between service identities | High | May change between releases |

**API gateways.** Every external connection to the DDTE control system terminates at an API gateway; external clients never connect to internal components. Each external surface (endpoint and operator) has its own gateway, built on [Envoy](https://www.envoyproxy.io/) (Apache 2.0, CNCF) rather than custom code. A gateway enforces TLS on every connection, authenticates callers and checks their roles against an external AAA system through Envoy's external authorization, applies rate limits, hides the internal architecture, and load-balances across service replicas. It passes the verified identity to the services behind it; fine-grained policy, such as which intent templates, destinations and security groups a tenant may use, stays in the identity and policy service. Every agent site has an endpoint gateway, either a regional Envoy in front of the site's agents or, in small deployments, a sidecar beside each agent; it holds the long-lived session streams; because clients replay their state on reconnect, sessions can move between agents without affinity. Components inside the boundary still authenticate each other with mTLS. Network feeds from routers to collectors (BMP, gNMI) are not HTTP and do not pass through the gateways; they are protected by layer-4 load balancing, ACLs and TLS for gNMI and the Service Layer API.

**Common types.** A shared package defines the request envelope, intent-template references, carriers and segment lists, the factored result form, leases, path IDs, endpoint capabilities and status details. A new app reuses these rather than inventing its own, so clients and SDKs work across apps.

**Operator API.** `ddte-registry` serves DDTE's part: intent templates, the color map, the basic policy, and views of reservations and association groups. The platform serves the rest: identity and policy, the attribute registry, operator topology files and allocation plans. It also carries the push model: instantiating policies on headends that did not request them. Visualization data such as vertex and edge IDs lives here.

**REST.** Each gRPC service is also served as REST through generated gateways and published OpenAPI definitions.

**MCP.** Each app exposes an MCP server generated from annotations in its protobuf definitions, so the MCP tools cannot drift from the API. MCP is on the operator surface only, under the same role-based access. The first release, in v1.2, offers read and what-if operations; any change an AI agent proposes needs explicit approval.

**CLI.** `ddtectl` is one command-line tool across all apps, built on the Operator API and the Go SDK and kept in its own repository. Core commands cover DDTE's registry (intent templates, the color map, reservations and association groups) and, when it is deployed, the platform (topology, attributes, identity and policy, allocations). DDTE's commands are part of the core, and each other app ships a plugin subcommand group, in the style of kubectl plugins (`ddtectl mrc …`), so a new app needs no change to the CLI's core. A debug flag shows debug-mode fields when the server allows them.

## Open questions

Design questions for this component. When one is decided, the text above changes to say the answer and the item is removed. Cross-cutting questions are in the [overview](../hld.md#open-questions).

- [ ] **Null-endpoint policies.** RFC 9256 allows an SR Policy with a null endpoint, for color-only steering. What does the TE agent compute a path to for such a policy: a destination named by the intent template (an anycast locator, or a set of egress PEs), or nothing, refusing the request with `NO_PATH` until a use case needs it?
