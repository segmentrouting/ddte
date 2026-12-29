# DDTE design: Southbound programming

Part of the project's design. The [overview](../hld.md) sets the goals, principles, phasing and architecture this document works within, and lists the other component designs. It covers both DDTE ([DDTE HLD](../ddte-hld.md)) and the platform ([platform HLD](../platform-hld.md)).

Southbound programmers are out-of-process plugins that apply desired state idempotently and report the state actually programmed. That report is what clients replay when they reconnect. Linux hosts are the v0.1 reference target, IOS-XR headends follow in v1.0, and eBPF/Cilium in v1.2.

| Target | Interface | Stage | Notes |
| --- | --- | --- | --- |
| IOS-XR headends | [Service Layer API](https://github.com/Cisco-Service-Layer/service-layer-objmodel): SR-TE policy service | v1.0 | Explicit segment lists and SRv6 binding SIDs, which also covers tier-3 binding-SID delivery on XR PEs. Policies are keyed by headend, color and endpoint; colors come from operator configuration, a mapping from path class to color |
| Linux hosts | Netlink seg6 routes (encapsulation) and seg6local (decapsulation into tenant tables) | v0.1 | Reference agent in `cmd/ddte-agent-linux/` |
| eBPF / Cilium | Cilium SRv6 datapath, or eBPF programs through cilium/ebpf | v1.2 | Non-Kubernetes workloads can use a local Cilium agent |
| Fabric switches | SONiC ACLs with arbitrary IPv6 masks ([sonic-swss #4404](https://github.com/sonic-net/sonic-swss/pull/4404)) | v2 | Emitted by the fabric policy emitter; NX-OS later |
| MRC NICs | AMD RDMA NICs; possibly NVIDIA ConnectX | v2 | Carrier sets installed through the NIC's privileged control interface, never by the tenant |
| Legacy headends | PCEP and BGP SR-policy gateway | v2 | Same agent APIs as any other headend |
| Later | VPP, DPUs, other vendors' headends | Later | Contributed adapters |

**Service Layer licensing.** The Service Layer API repository's LICENSE file reads "Cisco Confidential", but the project has permission to use the protobuf definitions: Bruce McDougall (Cisco Systems) gave consent on 2026-12-15 for use and redistribution of the protos, and of the Go code generated from them, in this Apache-2.0 repository. `NOTICE` records it, so outside contributors are not confused by the upstream license text. The protos are vendored unmodified in `third_party/cisco-service-layer/` at a pinned upstream commit and compiled with DDTE's own buf configuration, because the upstream Go module is not importable.

**Service Layer boundary.** Service Layer types stay at the edge. A collector, an adapter or a southbound programmer that talks to IOS XR may import `third_party/cisco-service-layer/`. Those types never appear in `api/`, `pkg/` or the normalized topology model; adapters convert them at the boundary.
