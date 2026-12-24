# Proposal: v1.0 endpoint and registry API

Status: proposed, for review. Roadmap sub-project 19; target release: v1.0, first. `docs/roadmap.md` tracks it; this file is its writeup. Once it is reviewed and merged, the `api/` change follows as its own pull request, before any code for sub-projects 20 and 21 that uses it.

## Scope

The API changes v1.0 needs, written before any registry code:

1. Additions to the Endpoint API: colors, priority, association groups, weighted segment lists with their reservation, and binding-SID delivery.
2. The `ddte-registry` API: the bandwidth registry, the group registry, and the intent templates and color map.
3. How scheduled and admit-only reservations enter, as `docs/design/registry.md` requires.

The registry's API is part of DDTE and never goes through the platform. The proposal follows `docs/design/apis.md`, `docs/design/registry.md` and `docs/design/apps.md`. Where those leave a choice open, the choice is listed under Open choices, with options, and is not decided here.

## What the protos already have

The `v1alpha1` protos already carry more of v1.0 than the designs might suggest, so most changes are additive:

| v1.0 feature | Already in `api/` | Missing |
| --- | --- | --- |
| Guaranteed bandwidth | `PathRequest.bandwidth_bps`, `InstalledPath.bandwidth_bps`, `REASON_RESERVATION_FAILED`, `REASON_PREEMPTED`, `PathUpdate` with a reason | Priority; what the endpoint learns from a refusal |
| Weighted segment lists | `PathResult.primary` is a repeated `Instruction`; `Srv6Instruction.weight` | The meaning of the weights, the reservation derived from them, and a capability for endpoints that cannot spread by weight |
| Association groups | `AssociationGroupRequest` (the workload shape); `Diversity`; `PathResult.achieved_diversity` | The single-destination shape: an association type and ID on `PathRequest`; the agent-to-agent relay |
| Colors | `IntentTemplateRef` by name; `IntentTemplateService` in `ddte.operator.v1alpha1` | A color on the request; the color map |
| Binding SIDs | `BindingSidInstruction` in `Instruction` | Nothing expected beyond documenting delivery; confirm in review |
| Registry | None | The whole `ddte.registry.v1alpha1` package |

## Endpoint API additions

All additive; no field number is reused and nothing breaks.

**Colors and intent templates.** `PathRequest` gains `oneof template { IntentTemplateRef intent_template; uint32 color; }`, replacing the plain `intent_template` field (field number kept, so the bytes on the wire do not change; `buf breaking` reports a field moving into a oneof, which `v1alpha1` allows, and the change is noted in `api/CHANGELOG.md`). A router headend asks by color; the agent maps it through the color map from `ddte-registry`. A colored request may override the template's parameters, which are the fields already on the request: bandwidth, priority and association. `PathResult` and `InstalledPath` echo the `color` next to `intent_template`, so a replay recomputes under the same template.

**Priority.** `PathRequest.priority` (`optional uint32`, 0 highest to 7 lowest, as the registry design sets). Unset means the template's default. `InstalledPath` echoes it for replay. Preemption reaches the holder as a `PathUpdate` with `REASON_PREEMPTED`; no new message is needed.

**Association groups.** Two shapes, as `docs/design/apis.md` describes:

- The single-destination shape: `PathRequest.association` is a message `Association { AssociationType type; string id; }`, with `AssociationType` covering disjoint and co-routed (RFC 8697, RFC 8800), and the ID shared by every headend's request in the group. `PathResult` and `InstalledPath` echo it. `PathResult.achieved_diversity` already reports what was achieved.
- The whole-group shape is the existing `AssociationGroupRequest`. v1.0 implements it; the v0.1 `REASON_UNIMPLEMENTED` answer goes away for agents that do. The registry sees both as one association group.

The tenant is taken from identity, as for every request; neither shape carries it.

**Weighted segment lists and their reservation.** `PathResult.primary` already holds several instructions, each with a `weight`. v1.0 fixes the meaning: when one path lacks the capacity, the agent returns several segment lists whose weights are proportional to the bandwidth each carries, and the endpoint spreads traffic by weight. A weight of 0 still means equal weighting, as in `Srv6Instruction`. New fields:

- `PathResult.reserved_bps` (`optional uint64`): the bandwidth reserved for the whole result, which may be less than requested only if the request allowed it (see `min_bandwidth_bps` below).
- `PathRequest.min_bandwidth_bps` (`optional uint64`): the least bandwidth worth reserving. Unset means all or nothing, as now.
- `Capabilities.weighted_supported` (`bool`) and `Capabilities.max_segment_lists` (`uint32`): an endpoint that cannot spread by weight, or holds only so many lists per destination, says so once in Hello. An agent never returns more lists than the endpoint declared and returns `REASON_CAPABILITY_INSUFFICIENT` rather than truncate, as for SID depth.

**What a refusal tells the endpoint.** The registry's refusal names links, but the Endpoint API returns instructions, never topology, so the endpoint never sees a link. `ErrorDetail` gains `optional uint64 available_bps`: the most bandwidth the agent could reserve for this request at this priority. It is not topology.

**Binding SIDs.** `BindingSidInstruction` is in `Instruction` today and is expected to be enough: the endpoint receives a binding SID and the headend or gateway holds the explicit path, which the Southbound push (sub-project 7) programs. The proposal adds no field. If review finds one is needed, for example a lease for the binding SID's policy, it goes into the same `api/` change.

**Scheduled and admit-only requests.** See the registry section: both are reservations the registry accounts, and the Endpoint API needs one addition for the second.

## Registry API

A new package `ddte.registry.v1alpha1` in `api/proto/ddte/registry/v1alpha1/`. Its callers are TE agents (the Internal API surface: mTLS between service identities) and operators (the Operator API surface: OIDC with roles, through `ddtectl`). The services:

**BandwidthService** (agents call it).

| RPC | What it does |
| --- | --- |
| `Reserve` | Reserves `repeated LinkBandwidth { link_key, bandwidth_bps }` at a priority for a reservation ID, on every link or none, in one database transaction. The request also carries the headend key, and an optional `start_time` and `end_time`. On refusal it returns `repeated LinkShortfall { link_key, available_bps }` for the links that lack capacity, at that priority |
| `Resize` | Changes the amount on every link of an existing reservation, atomically |
| `Move` | Make before break: reserves the new links under the same reservation, and charges links the old and new paths share once |
| `Release` | Releases a reservation, with a reason code |
| `Confirm` | Used after a headend replays to a new agent: the agent lists the reservations it kept, and the registry reconfirms them and reports any it no longer holds |
| `WatchAvailable` | Server stream of available bandwidth per link and priority, with a version; the first message is a full snapshot, then changes. Agents subscribe, so they compute against current availability without asking per request |
| `WatchPreemptions` | Server stream of reservations preempted, with the preempting priority, so the holder's agent can push a `PathUpdate` |

Links are named by the topology model's link key. The registry never sees segment lists, weights or intents, as the design says.

**GroupService** (agents call it).

| RPC | What it does |
| --- | --- |
| `Designate` | Takes an association key (type and ID, scoped by the caller's tenant) and the asking agent's address. If no agent is designated, the asker becomes the designated TE agent, atomically; otherwise the current designation is returned |
| `Renew` | The designated agent keeps its designation alive; if it stops, the designation expires and the next agent to ask takes over, and members replay |
| `Get` | Returns the designated agent for a key |

Relaying is between agents, not through the registry: an agent that is not designated sends its member's request to the designated one over a new internal service `AssociationRelayService`, in `ddte.endpoint.v1alpha1` or an agent-internal package (see Open choices), and returns the designated agent's answer to its own client.

**TemplateService** (agents and operators call it). Serves intent templates and the color map to every TE agent so that every agent applies the same template for a color. Agents call `WatchTemplates`, a server stream with a version, and cache; operators call the create, get, list and delete RPCs `IntentTemplateService` has today, plus `SetColor`, `GetColor`, `ListColors` and `DeleteColor`, where a color entry maps a `uint32` color to a template name and default parameters (priority, bandwidth, association type). The `IntentTemplate` message stays as it is. `IntentTemplateService` moves from `ddte.operator.v1alpha1` to the registry package; that is a breaking change, allowed in `v1alpha1` and noted in `api/CHANGELOG.md`.

**Operator views** (operators call them, read-only): `ListReservations` and `ListAssociationGroups`, filtered by headend, priority or link.

**Basic policy** has no RPC: it is a file the registry reads, mapping mTLS identities to the templates they may use and to their trust tier.

**Scheduled reservations.** `Reserve` carries `start_time` and `end_time` from the first version, as the design requires. v1.0 admits only an unset `start_time` (immediate) and returns `REASON_UNIMPLEMENTED` otherwise, so adding scheduling later changes behavior and not the schema. An orchestrator (Slurm, Kubernetes) books bandwidth ahead through the operator surface, as the registry's own `CreateReservation` (operator RPC, same fields), not through an agent.

**Admit-only requests.** A host that selects its own paths reserves their bandwidth at the registry, accounted like any other reservation. The registry takes links and amounts only, and a host holds segment lists and no links. The proposed route is a new Endpoint API call, `ReservePaths`, in which the endpoint sends the segment lists it chose and a bandwidth; the agent resolves them to links, calls `Reserve`, and returns the lease. See Open choices.

## Open choices for the maintainer

1. **Where the registry learns link capacity** (the design's open question in `docs/design/registry.md`). The API is the same for all three options; only who calls what differs. (a) The registry reads the same topology feeds as agents and keeps only link keys and bandwidth attributes: one source of truth, works without the platform, and needs the adapters in a second binary. (b) Each agent reports capacities with its reservations (`LinkBandwidth` gains `link_capacity_bps`) and the registry keeps the latest: no feed in the registry, but capacities are as fresh as the busiest agent. (c) The operator configures them through a `SetLinkCapacity` RPC: simple, but drifts from the network.
2. **Admit-only through the agent or directly.** The design says a host may reserve "directly at the registry". A host has no link keys, and giving it the topology breaks the rule that the Endpoint API never returns topology. Options: `ReservePaths` through the agent, as above (the proposal's lean); direct registry access for operator-managed endpoints only, which know their links.
3. **One priority or a setup and hold pair.** The design says priorities allow preemption. RSVP-TE has a setup priority (what a request may preempt) and a hold priority (what protects it). One priority is simpler; a pair avoids preemption loops between equals.
4. **Link key stability.** Agents must use the same link key for a link whatever their feed (Service Layer, IS-IS over gNMI, recorded). The keys in `internal/topology/keys.go` are built from IGP node IDs and link addresses; whether every feed produces identical keys has not been shown. If not, `LinkBandwidth` needs the key's parts.
5. **Registry attribution of reservations.** A reservation belongs to the headend's SR Policy, but the caller is an agent. Options: the registry trusts the agent's service identity and takes the headend key from the request; or the agent forwards a signed assertion of the headend's identity. The first is simpler and matches mTLS between components.
6. **Where `AssociationRelayService` lives.** In the endpoint package, which is the frozen surface, or an agent-internal package, which may change between releases. The proposal leans internal.
7. **Moving `IntentTemplateService`.** Move it to the registry package (breaking, once, in `v1alpha1`), or keep it in `ddte.operator.v1alpha1` and have the registry serve it from there. The proposal leans to moving it, so `ddte.operator` keeps only what the platform serves.

## Depends on

The HLD and `docs/design/apis.md`, `docs/design/registry.md` and `docs/design/apps.md`. The current `v1alpha1` protos. Sub-project 7 for the binding-SID programming that `BindingSidInstruction` relies on.

## Acceptance criteria

The proposal is reviewed and merged, with the open choices decided by the maintainer; each decided choice changes the text of the design document it belongs to (`docs/design/registry.md` or `docs/design/apis.md`), as `AGENTS.md` requires for design questions. Then the `api/` change lands in its own pull request, passing `buf lint` and `buf breaking`, with breaking changes noted in `api/CHANGELOG.md`, before any code for sub-projects 20 and 21 that uses it.
