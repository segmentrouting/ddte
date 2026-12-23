# Proposal: Southbound push

Status: not started. Roadmap sub-project 7; target release: v1.0 (IOS XR), v1.2 (SONiC). `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

The operator-push half of the HLD, for IOS XR in v1.0 and SONiC in v1.2 (the first non-Cisco target, verified with SONiC-VS in containerlab). For IOS XR: a programmer plugin that installs SR policies with explicit segment lists and binding SIDs on IOS XR headends through the Service Layer API, applies desired state idempotently and reports the state actually programmed. PCEP and gNMI configuration are possible later targets. `sl_srte_policy.proto` shapes the design:

- Explicit candidate paths are built from the encoder's SID list, with the behavior and SID structure given per SID, because IOS XR packs uSIDs itself.
- Colors come from operator configuration, a mapping from path class to color; DDTE does not allocate them. Steering traffic into a policy stays in router or BGP configuration.
- Binding SIDs are dynamic only for now. The allocated value is learned from the SR policy data in the BGP-LS stream.
- Each headend has one owning programmer, because the router allows one session per client ID.
- The `operation_id` keeps increasing across failover, for example derived from the store's sequence.
- The programmer chooses PRESERVE or DELETE persistence per policy and handles the Start and End of replay.
- An optional lower-preference dynamic candidate path acts as a fallback if DDTE is unreachable.

The programmer may import `third_party/cisco-service-layer/`; its types do not leave the plugin.

## Depends on

WP4, and the push API, which starts as a proposal and an `api/` change.

## Acceptance criteria

The push API is reviewed and merged before the plugin; the plugin installs, updates make-before-break and removes a policy on an XRd headend; repeating the same desired state changes nothing; the reported state matches the router's; a restart rebuilds state from the router without disrupting installed policies. Service Layer protobuf files are used with the permission recorded in `NOTICE`.
