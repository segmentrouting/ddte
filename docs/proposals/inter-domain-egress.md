# Proposal: Inter-domain topology and egress steering

Status: scope only. Roadmap sub-project 15; target release: Not scheduled. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

This is a platform sub-project: the central BGP tables and EPE data come from the platform's BMP collection, and DDTE uses them through a platform API when the platform is deployed. Extend DDTE's model beyond the SRv6 domain, so a request can name a destination anywhere: in another data center behind an eBGP fabric, in a partner network, or across the internet. DDTE computes explicit paths only where it has full topology and SRv6 control. Beyond that it chooses the exit and, where BGP data allows, the remote ingress, and says plainly which part of the path it does not control.

- **BGP unicast in the global table.** Ingest BMP `peer` and `unicast_prefix_v4/v6` messages (post-policy Adj-RIB-In and Loc-RIB where available) into the composite layers, keeping every advertisement with its path attributes, as the Jalapeno mapping note already requires. VPN prefixes stay out of scope here and follow as their own extension.
- **External domains as graph elements.** An AS-level layer: each external AS is a vertex, with edges from observed AS adjacencies in AS paths and from eBGP sessions. Where an external domain exports BMP itself, such as an eBGP-only data center fabric with an AS per switch, its sessions become links and its switches become nodes, so the fabric's real topology is in the graph even without an IGP.
- **Exit points.** Each pair of a border router and an external peer is an exit, with the prefixes it offers and, where the lab or network advertises them, SRv6 peer SIDs for steering to that exact peer. Without a peer SID, the exit is reached by the border router's uN and the router's own BGP decision.
- **Remote ingress selection.** For a destination with several possible ingress points into its domain, DDTE chooses the exit whose advertisements lead to the wanted ingress, using only what BGP carries (AS path, next hop, communities including large communities, MED) and measured performance per exit. It never claims control beyond the exit. Where the remote domain is SRv6 and cooperates, for example another DDTE deployment or a customer's own backbone, the path can carry the remote ingress router's SID across the boundary.
- **Paths with segments of different control.** A path result describes each segment as explicit (SRv6 under DDTE control), steered (DDTE chose the exit or ingress) or routed (BGP decides). Metrics beyond the exit are absent unless measured, following the presence rules.
- **Measured exits.** Per-exit latency and loss toward destination prefixes, from active probes or SRv6 Path Tracing, written as attributes with provenance (sub-project 4), so a profile can ask for the lowest-latency exit to a destination. Published work on edge egress steering is prior art here: Google's Espresso and Meta's Edge Fabric (both SIGCOMM 2017).

## Scale

 A full internet table is about a million IPv4 and a few hundred thousand IPv6 prefixes, received from several peers. Prefixes are not graph vertices at that scale: advertisements live in plain tables, the graph stays at node, exit and AS level, and agents resolve destinations with an in-memory longest-prefix-match table. Import can be limited by policy to prefixes of interest.

Prefixes are stored in Postgres, keyed by prefix, with a source column naming the BMP router and BGP peer each came from; the GoBMP adapter never holds them in memory. A del message removes a prefix by key. A BMP peer-down, which BGP-LS ignores because it says nothing about the IGP topology, does carry meaning here: it comes with dels for what that peer originated, and the store also deletes by source on a peer-down, so a prefix only that peer announced goes and one another peer announces stays. The 1 GiB size cap on the `goBMP` stream (`nats-stream-max-bytes`) bounds what a restart replays; see `docs/decisions.md`, 2026-12-24.

## Depends on

WP3 (BGP advertisements kept as the mapping note requires); WP4 (graph layers and encoder); sub-project 4 for measured exits; sub-project 6 for the lab. This proposal comes first, then an update to the HLD's scope and data model sections, then an `api/` change for the AS-level layer, exits, path segments with their control class, and destinations outside the domain.

## Acceptance criteria

- The proposal and HLD update are reviewed and merged, then the API change, before any code that uses them.
- A lab extends srv6-labs-22 with an eBGP data center fabric that exports BMP (FRR or SONiC, an AS per switch), two transit ASes standing in for the internet, and a remote site reachable through two ingress routers. SRv6 peer SIDs are advertised on at least one border router.
- The graph contains the external fabric's switches and sessions, the AS-level layer and every exit, and matches a manifest of expected counts.
- For a destination at the remote site, requests return: an explicit SRv6 segment to the chosen border router and peer, using the peer SID where one exists; the remaining segments marked steered or routed; and metrics only where they are known or measured.
- Packet capture shows traffic arriving at the intended remote ingress for each of: an operator-pinned ingress, lowest measured latency, and avoiding an AS or a country (from AS path and operator attributes). When BGP gives no way to reach the requested ingress, the request fails with a clear reason instead of silently using another.
- A synthetic BMP feed the size of a full IPv4 and IPv6 table, from several peers, is ingested at a recorded rate and memory cost, and the topology service keeps serving snapshots and changes while it loads.
