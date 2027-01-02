# Proposal: v1.0 endpoint and registry API

Status: built (the `api/` change merged in #94); the link-key test is open and moves to sub-project 1a. Roadmap sub-project 19; target release: v1.0, first. `docs/roadmap.md` tracks it; this file is its writeup. The maintainer's decisions on the earlier open choices are in `docs/design/registry.md` and `docs/design/apis.md`, which win where this proposal differs. Once the proposal is merged, the `api/` change follows as its own pull request, before any code for sub-projects 20 and 21 that uses it.

## Scope

The API changes v1.0 needs, written before any registry code:

1. Additions to the Endpoint API: colors and SR Policies, reservation priorities, association groups, weighted segment lists with their reservation, candidate-path identity, and binding-SID delivery.
2. The `ddte-registry` API: the bandwidth registry, the group registry, and the intent templates and color map.
3. How scheduled and admit-only reservations enter.
4. The fields a future PCEP or BGP SR Policy front end and multi-domain operation need, so they do not force a later change to the frozen Endpoint API.

The registry's API is part of DDTE and never goes through the platform. The model is [RFC 9256](https://www.rfc-editor.org/rfc/rfc9256) (SR Policy architecture), with [RFC 8231](https://www.rfc-editor.org/rfc/rfc8231), [8664](https://www.rfc-editor.org/rfc/rfc8664), [8800](https://www.rfc-editor.org/rfc/rfc8800), [9603](https://www.rfc-editor.org/rfc/rfc9603), [9830](https://www.rfc-editor.org/rfc/rfc9830) and [9862](https://www.rfc-editor.org/rfc/rfc9862) for what a PCEP or BGP front end carries. Composite candidate paths and per-flow steering are out of scope.

## What the protos already have

Most changes are additive:

| v1.0 feature | Already in `api/` | Missing |
| --- | --- | --- |
| Guaranteed bandwidth | `PathRequest.bandwidth_bps`, `InstalledPath.bandwidth_bps`, `REASON_RESERVATION_FAILED`, `REASON_PREEMPTED`, `PathUpdate` with a reason | Setup and hold priorities; what the endpoint learns from a refusal |
| Weighted segment lists | `PathResult.primary` is a repeated `Instruction`; `Srv6Instruction.weight` | The meaning of the weights (RFC 9256: at least 1), the reservation derived from them, a capability for endpoints that cannot spread by weight |
| Association groups | `AssociationGroupRequest` (the workload shape); `Diversity`; `PathResult.achieved_diversity` | The single-destination shape and its RFC 8800 disjointness requirement; the agent-to-agent relay |
| Colors | `IntentTemplateRef` by name; `IntentTemplateService` in `ddte.operator.v1alpha1` | `SrPolicyKey`, a color on the request, the color map |
| Candidate paths | `PathResult.primary` and `backup` | Preference, candidate-path identity, state reports |
| Binding SIDs | `BindingSidInstruction` in `Instruction` | See Binding SIDs below |
| Registry | None | The `ddte.registry.v1alpha1` package |

## Common types

New messages in `ddte.common.v1alpha1`:

- **`SrPolicyKey { headend, color, endpoint }`** ([RFC 9256](https://www.rfc-editor.org/rfc/rfc9256) section 2.1). `headend` and `endpoint` are addresses. `color` is non-zero; 0 is rejected with `REASON_INVALID_REQUEST`. `endpoint` may be null (`0.0.0.0` or `::`), for color-only steering; what the agent computes for a null endpoint is an open design question in `docs/design/apis.md`, so v1.0 may refuse it with `REASON_NO_PATH`.
- **`CandidatePathId { protocol_origin, originator, discriminator }`** ([RFC 9862](https://www.rfc-editor.org/rfc/rfc9862), [RFC 9256](https://www.rfc-editor.org/rfc/rfc9256) section 2.6). `protocol_origin` carries RFC 9256's values (PCEP 10, BGP SR Policy 20, configuration 30) and one DDTE value, `APPLICATION`, for what DDTE programs through the Service Layer API, which IOS XR lists as type `A` (application-derived) in `show ip route`, not as configuration; a PCEP or BGP front end maps a candidate path to 10 or 20 when it speaks those protocols. `originator` is `(asn, address)` and names the DDTE instance, not the agent that happens to serve the headend. `discriminator` is stable across agent failover, so a new agent's path replaces the old candidate path instead of adding a second one. The three fields map one to one onto PCEP ([RFC 9862](https://www.rfc-editor.org/rfc/rfc9862)) and BGP SR Policy ([RFC 9830](https://www.rfc-editor.org/rfc/rfc9830)).
- **`CandidatePathInfo { id, preference, name }`**: the identity, the RFC 9256 preference, and the optional candidate-path name.
- **`CandidatePathState`**: `ACTIVE`, `BACKUP`, `INACTIVE`, `INVALID` (the state reports of [RFC 8231](https://www.rfc-editor.org/rfc/rfc8231) and the selection of RFC 9256).
- **`ReservationOwner`**: `oneof { SrPolicyKey sr_policy; PathClassKey path_class }`. A router headend owns a reservation per SR Policy; for many hosts in one path class, the owner is the class, an opaque ID the agents derive the same way (attachment point, destination prefix, intent template). It replaces a free-form reservation ID and a headend key.
- **`Association { type, id, disjointness }`**, with `AssociationType` (disjoint, co-routed) and `Disjointness { level, strict, prefer_shortest_path }` per [RFC 8800](https://www.rfc-editor.org/rfc/rfc8800): `level` reuses `Diversity` (link, node, SRLG, SRLG and node), `strict` means no best-effort fallback, and `prefer_shortest_path` is the RFC's shortest-path flag. `PathResult.achieved_diversity` stays.
- **`SegmentDetail`**: see Router headends.

Priorities are named so they cannot be confused: `reservation_setup_priority` and `reservation_hold_priority` (0 highest to 7 lowest, as in RSVP-TE and PCEP) and `computation_priority` (0 to 255, lower is higher, default 128, RFC 9256's per-policy priority, which orders recomputation). The three are unrelated.

## Endpoint API additions

All additive except the weight rule below; no field number is reused.

**Colors.** `PathRequest` gains `oneof template { IntentTemplateRef intent_template; uint32 color; }`, replacing the plain `intent_template` field (field number kept, so the bytes on the wire do not change; `buf breaking` reports a field moving into a oneof, which `v1alpha1` allows, and the change is noted in `api/CHANGELOG.md`). A colored request carries the SR Policy's endpoint as `destination.address`; the headend comes from the caller's identity (its validated source address), never from a field. The agent forms the `SrPolicyKey` and maps the color to a template through the color map. `PathResult` and `InstalledPath` echo the `SrPolicyKey` and the `color`, so a replay recomputes under the same template.

**Priorities and optional names.** `PathRequest` gains `reservation_setup_priority` and `reservation_hold_priority` (`optional uint32`, 0 to 7). The hold priority is never weaker than the setup priority (numerically no larger), or the request is `REASON_INVALID_REQUEST`; setting one value sets both. It also gains `computation_priority` (`optional uint32`, 0 to 255, default 128), `policy_name` and `candidate_path_name` (`optional string`). `InstalledPath` echoes all of them. Preemption reaches the holder as a `PathUpdate` with `REASON_PREEMPTED`.

**Association groups.** Two shapes, as `docs/design/apis.md` describes. The single-destination shape adds `PathRequest.association`, shared by every headend's request in the group; `PathResult` and `InstalledPath` echo it. The whole-group shape is the existing `AssociationGroupRequest`, which v1.0 implements; its disjointness requirement is the same `Disjointness`. The registry sees both as one association group. The tenant comes from identity; neither shape carries it.

**Weighted segment lists.** A segment list's weight is at least 1, and an unset weight means 1 ([RFC 9256](https://www.rfc-editor.org/rfc/rfc9256) makes 0 invalid). `Srv6Instruction.weight` and `UsidSequence.weight` are proto3 integers, so 0 on the wire means unset and is treated as 1; the agent never sends 0 to a headend. This replaces the field comment "0 means equal weighting" and is noted in `api/CHANGELOG.md`. When one path lacks the capacity, the agent returns several segment lists with weights proportional to the bandwidth each carries. New fields: `PathResult.reserved_bps` (`optional uint64`, the bandwidth reserved for the whole result); `PathRequest.min_bandwidth_bps` (`optional uint64`, the least worth reserving; unset means all or nothing); `Capabilities.weighted_supported` (`bool`) and `Capabilities.max_segment_lists` (`uint32`). An agent never returns more lists than declared and returns `REASON_CAPABILITY_INSUFFICIENT` rather than truncate.

**What a refusal tells the endpoint.** The registry's refusal names links, but the Endpoint API returns instructions, never topology. `ErrorDetail` gains `optional uint64 available_bps`: the most bandwidth the agent could reserve for this request at this priority. It is not topology.

**Admit-only: `ReservePaths`.** A new RPC (unary, and a Session message) in which the endpoint sends the segment lists it chose, with weights, a destination, a bandwidth and priorities. The agent resolves each list to links, calls the registry's `Reserve`, and returns a lease and `reserved_bps`. A list that does not resolve to exactly one sequence of links, for example a node SID across equal-cost paths, is `REASON_INVALID_REQUEST`: reserved paths are strict, as the DDTE draft says (the design question on encoding reserved paths in `docs/design/apps.md` is related). The endpoint never talks to the registry.

**Binding SIDs.** `BindingSidInstruction` needs no new field. The headend or PE allocates the binding SID, the programmer reports it, and the agent returns it to a tier-2 endpoint; tier-2 binding SIDs use RFC 9256's drop-upon-invalid, which the programmer sets on the policy and the endpoint never sees. What changes is timing: the agent cannot return the binding SID until the programmer has installed the policy and reported it, so a request waits for that, for a bounded time, or fails (see Decisions pending in the design documents).

## Router headends

For a router headend a result is an explicit candidate path of the SR Policy. These fields are optional, so endpoints that are not routers ignore them.

- **Candidate path.** `PathResult` gains `sr_policy` (`SrPolicyKey`), `candidate_path` (`CandidatePathInfo`, the primary) and `backup_candidate_path` (`CandidatePathInfo`). The backup is a second candidate path with a lower preference and its own discriminator, derived from the primary's. `PathResult.backup` still carries its segment lists. The backup holds no reservation (see the decision below).
- **State.** `InstalledPath` reports `candidate_path_state` for each candidate path it has programmed.
- **Segment detail.** Tier-1 (operator-managed) endpoints are allowed to see topology; segment detail is one case. When a router headend asks (`PathRequest.want_segment_details`), each `Srv6Instruction` may carry `repeated SegmentDetail { type, nai, sid_structure, kind, domain }`: the segment type and node or adjacency identifier ([RFC 8664](https://www.rfc-editor.org/rfc/rfc8664)), the SID structure ([RFC 9603](https://www.rfc-editor.org/rfc/rfc9603)), and a `kind` that marks a node, adjacency, EPE peer SID, or another domain's binding SID. The headend uses it to verify SIDs.
- **Future PCEP front end.** [RFC 9862](https://www.rfc-editor.org/rfc/rfc9862) carries one segment list per candidate path, so weighted segment lists over PCEP need `draft-ietf-pce-multipath`. The proposal assumes a PCEP front end depends on it.

## Registry API

A new package `ddte.registry.v1alpha1` in `api/proto/ddte/registry/v1alpha1/`. Its callers are TE agents (the Internal API surface: mTLS between service identities) and operators (the Operator API surface: OIDC with roles, through `ddtectl`). The registry trusts the calling agent's mTLS identity, takes the `ReservationOwner` from the request, and logs which agent made each change.

**BandwidthService** (agents call it).

| RPC | What it does |
| --- | --- |
| `Reserve` | Reserves `repeated LinkBandwidth { link_key, bandwidth_bps, link_capacity_bps }` for a `ReservationOwner`, with setup and hold priorities and an optional `start_time` and `end_time`, on every link or none, in one database transaction. `link_capacity_bps` is the BGP-LS maximum reservable bandwidth from the agent's feed; the registry keeps the latest value per link and counts every change as a metric. On refusal it returns `repeated LinkShortfall { link_key, available_bps }` |
| `Resize` | Changes the amount on every link of an existing reservation, atomically |
| `Move` | Make before break: reserves the new links under the same owner and charges links the old and new paths share once. A switchover to a backup candidate path is a `Move` to the backup's links, because only the active path holds a reservation |
| `Release` | Releases a reservation, with a reason code |
| `Confirm` | After a headend replays to a new agent, the agent lists the reservations it kept; the registry reconfirms them and reports any it no longer holds |
| `WatchAvailable` | Server stream of available bandwidth per link and priority, with a version: a full snapshot first, then changes. "Available at priority p" is the capacity minus what is held at a hold priority at least as strong as p, which a request with setup priority p cannot preempt |
| `WatchPreemptions` | Server stream of preempted reservations with the preempting priority, so the holder's agent can push a `PathUpdate` |

The registry reads no topology feed and never sees segment lists, weights or intents.

**GroupService** (agents call it).

| RPC | What it does |
| --- | --- |
| `Designate` | Takes an association key (type and ID, scoped by the tenant the agent asserts) and the asking agent's address. If no agent is designated, the asker becomes the designated TE agent, atomically; otherwise the current designation is returned |
| `Renew` | The designated agent keeps its designation alive; if it stops, the designation expires, the next agent to ask takes over, and members replay |
| `Get` | Returns the designated agent for a key |

Relaying is between agents: an agent that is not designated sends its member's request to the designated one over `AssociationRelayService`, in an agent-internal package (`ddte.agentinternal.v1alpha1`), not `ddte.endpoint`, and returns the answer to its own client.

**TemplateService** (agents and operators call it). `IntentTemplateService` moves from `ddte.operator.v1alpha1` to `ddte.registry.v1alpha1` (breaking, allowed in `v1alpha1`, noted in `api/CHANGELOG.md`); the `IntentTemplate` message and its RPCs stay. It gains `SetColor`, `GetColor`, `ListColors` and `DeleteColor`, where a color entry maps a non-zero `uint32` color to a template name and default parameters (priorities, bandwidth, association type). Agents call `WatchTemplates`, a server stream with a version, and cache, so every agent applies the same template for a color.

**Operator views** (read-only): `ListReservations` and `ListAssociationGroups`, filtered by owner, priority or link.

**Basic policy** has no RPC: it is a file the registry reads.

**Scheduled reservations.** `Reserve` carries `start_time` and `end_time` from the first version. v1.0 admits only an unset `start_time` (immediate) and returns `REASON_UNIMPLEMENTED` otherwise, so adding scheduling later changes behavior, not the schema. The registry has no topology, so an orchestrator (Slurm, Kubernetes) books ahead through an agent, as `ReservePaths` does, not at the registry.

## Link and node keys

The registry names links by the topology model's link key, and every feed must produce the same key for the same link. Today `internal/topology/keys.go` builds a node key from the domain ID and the IGP router ID, and a link key from the domain ID, the MT, both node keys and each end by interface ID when the source has one and by IP address otherwise. The domain ID is the BGP-LS instance identifier (GoBMP's `domain_id`, the Service Layer's `InstanceId`). The keys deliberately leave out the protocol (so one router's Level 1 and Level 2 records are one node) and the AS. Two things follow:

- The Service Layer capture reports `InstanceId` 0 in every entry, so its domain ID is a setting and not data (the open question in `docs/open-questions.md`, "Where does the Service Layer adapter get the domain ID?"). Multi-domain operation (roadmap 15) needs the domain in the key to be real; the answer to that question decides it.
- An end named by interface ID in one feed and by IP address in another would give two keys for one link.

If the keys differ between feeds, the adapters are fixed, not the API.

## Decisions

The maintainer's decisions on this proposal's earlier open choices are recorded in the design documents, which win over this file:

1. **Link capacity**: agents report it with reservations; the registry reads no feed (`docs/design/registry.md`, Link capacity).
2. **Admit-only**: through the agent (`docs/design/registry.md`, `docs/design/apis.md`).
3. **Priorities**: setup and hold, 0 to 7, distinct from RFC 9256's priority (`docs/design/registry.md`).
4. **Link keys**: identical across feeds (`docs/design/registry.md`); the acceptance criteria test it.
5. **Attribution**: the registry trusts the agent's mTLS identity and logs it (`docs/design/registry.md`).
6. **Relay service**: agent-internal (`docs/design/apis.md`).
7. **`IntentTemplateService`**: moves to the registry package (this proposal; breaking, noted in `api/CHANGELOG.md`).

The null-endpoint question is already in `docs/design/apis.md` under Open questions.

## Decisions pending in the design documents

The maintainer decided these on this proposal; the design documents change to match (`docs/design/registry.md`, `docs/design/apis.md`, `docs/design/security.md`):

- **Inactive candidate paths release their reservation after the cleanup timer.** When a candidate path becomes inactive or invalid at the headend (RFC 8231 state reports), its reservation is kept until the cleanup timer expires and then released, so a path that is inactive only briefly keeps its bandwidth; the agent requests the bandwidth again if the path becomes active later.
- **Only the active candidate path holds a reservation; a backup holds none.** The registry keeps one reservation per owner, the SR Policy or path class, and that reservation is for the links of the active candidate path. When the headend switches to the backup, the agent calls `Move`, which reserves the backup's links and then releases the old ones, make before break, charging links the two paths share once. A switchover can therefore be refused if the backup's links no longer have the bandwidth; the old reservation then stays and the agent keeps the active path. Reserving for backups may become an intent-template option later; it would need the registry to hold more than one reservation per owner, which the schema does not allow today.
- **Tier-1 endpoints may see topology.** Operator-managed endpoints may receive topology detail, such as segment types, NAIs and EPE or foreign-binding marks; tier-2 and tier-3 endpoints still receive instructions only. This changes the rule "the Endpoint API returns instructions, never topology, except in debug mode" for tier 1 (also in `AGENTS.md`).
- **Binding-SID timing.** A binding SID request waits, for a bounded time, for the programmer to report the SID the headend or PE allocated, and fails with a typed error if it does not; the reservation is released. The `api/` change adds `REASON_PROGRAMMING_FAILED` (gRPC `UNAVAILABLE`) for it. A pending result completed later by a `PathUpdate` is not used, since it would add a state to the frozen Endpoint API for a normally short delay.
- **Protocol origin.** DDTE sets `PROTOCOL_ORIGIN_APPLICATION`, a DDTE value outside RFC 9256's three, for paths it programs through the Service Layer API.

## Depends on

The HLD and `docs/design/apis.md`, `docs/design/registry.md` and `docs/design/apps.md`. The current `v1alpha1` protos. Sub-project 7 for the binding-SID programming `BindingSidInstruction` relies on.

## Acceptance criteria

The proposal is reviewed and merged, with its decisions in the design documents. Then the `api/` change lands in its own pull request, passing `buf lint` and `buf breaking`, with breaking changes noted in `api/CHANGELOG.md`, before any code for sub-projects 20 and 21 that uses it. The link-key test, that the same-hour Service Layer and GoBMP captures in `lab/datasets/srv6-labs-22/` produce identical link keys for every link (if they do not, the adapters are fixed, not the API), cannot be written until the Service Layer adapter exists, so it is an acceptance criterion of sub-project 1a (`docs/archive/proposals/service-layer-feed.md`).
