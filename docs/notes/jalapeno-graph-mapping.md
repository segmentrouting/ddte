# Jalapeno graph mapping: rules for the DDTE topology service

Status: reference note for WP3 (topology service) and WP2 (dataset manifest). Ideas, not code.

This note records how Jalapeno's `igp-graph` and `ip-graph` processors turn GoBMP messages into ArangoDB graphs, checked against the `srv6-labs-22` export, and what DDTE keeps, changes or drops. DDTE's model is defined in `ddte/topology/v1alpha1` and the brief's "Topology data model" section; where this note and the brief disagree, the brief wins until it is updated.

Jalapeno is Apache 2.0. We reuse its rules and lessons, not its code or structure.

## How Jalapeno is split

- **igp-graph** reads `ls_node`, `ls_link`, `ls_prefix` and `ls_srv6_sid` and writes `igp_domain`, `igp_node`, `igpv4_graph` and `igpv6_graph`.
- **ip-graph** reads `peer` and `unicast_prefix_v4/v6`, copies the IGP graphs into `ipv4_graph` and `ipv6_graph` (initial bulk copy, then a reconciliation loop every 10 seconds), and adds `bgp_node`, `bgp_prefix_v4/v6` and their edges.
- `l3vpn_v4/v6_prefix` are stored by GoBMP but not used in any graph.

DDTE does the same work in one writer (the topology service) and one transaction per batch, so there is no copy or reconciliation step: the composite IPv4 and IPv6 layers are views over one store, not copies.

## Nodes

**Jalapeno**

1. Skips BGP-LS records with `protocol_id` 7 (BGP) when building IGP graphs.
2. Domain key is `{protocol_id}_{domain_id}_{asn}`.
3. `igp_node` is a copy of the `ls_node` record (key = GoBMP key `{protocol_id}_{domain_id}_{area_id}_{igp_router_id}`), plus a `sids` array filled from `ls_srv6_sid` records matched on `igp_router_id` and `domain_id`. Each SID keeps its endpoint behavior, algorithm and SID structure.
4. Level merge: when two `ls_node` records share `igp_router_id` and `domain_id`, the Level 1 record is deleted and the Level 2 record is relabelled "ISIS Level 1-2". In the dataset, xrd15 and xrd16 go from 4 records to 2, giving 17 nodes.
5. Loopbacks (IPv4 /32, IPv6 /128) are stored on the node as a `prefixes` array rather than as prefix vertices.

**DDTE rules**

- Node key is `domain_id` + `igp_router_id`, with no protocol or area in it, so L1 and L2 records fold into one Node by construction instead of by deleting a document. The Node records both levels and both areas.
- Fields are merged, not taken from one record. In the dataset the Level 1 records of xrd15 and xrd16 have no `router_id`; the Level 2 records do. The merged Node keeps the union, and a conflicting value for the same field is logged and the Level 2 value wins.
- A Node exists only while at least one of its `ls_node` records exists. Withdrawing the L1 record of a two-level router removes Level 1 from the Node, not the Node.
- SIDs come from `ls_srv6_sid` and are keyed by node + SID, carrying behavior, algorithm, flags and SID structure. uN SIDs (behavior 48) are indexed per algorithm on the Node, because the computation library looks them up by (node, algorithm) constantly. A router in both IS-IS levels advertises each SID at both levels. Jalapeno's `ls_srv6_sid` document key has no protocol, so the two collapse into one document (the later write wins); DDTE tracks each advertisement by protocol, SID and MT, so a withdrawal at one level leaves the other's SID in place, and when the levels disagree the Level 2 values win.
- BGP-LS `protocol_id` 7 records are not discarded; they become BGP peering links (see below).

## IGP links

**Jalapeno**

1. One directed edge per `ls_link`, keyed by the GoBMP `ls_link` key.
2. MT decides the layer: an `mt_id_tlv` containing MT 2 goes to `igpv6_graph`, anything else to `igpv4_graph`.
3. Endpoints are resolved by `igp_router_id` / `remote_igp_router_id` + `domain_id` + `protocol_id` (plus `area_id` for OSPF). If not found, a Level 1 link falls back to the Level 2 node (needed after the level merge), then to any protocol.
4. Metrics, SIDs and delay fields are copied from the link. Missing numeric fields become 0.
5. Edges whose endpoints no longer exist are removed by a cleanup pass.

**DDTE rules**

- Link key is `domain_id` + MT + local node + local link ID or IP + remote node + remote link ID or IP (brief). Endpoint resolution is a lookup of the Node key, so the L1-to-L2 fallback disappears.
- Missing is not zero. A link without `unidir_link_delay` has no delay, and the computation library excludes it from delay-based computations unless the intent template sets a default. The same applies to TE metric, bandwidth and affinity. In the dataset 20 of the 108 IS-IS links have no delay; a zero there would make them the most attractive links in any delay-optimized path.
- Units are normalized at ingest: `max_link_bw_kbps` becomes bits per second; delays stay in microseconds.
- Affinity and application-specific attributes come from `app_spec_link_attr` (RFC 9294 style sub-TLVs), not only from the legacy admin-group field. Flex-Algo include-any constraints use the Flex-Algo application bit.
- uA SIDs (behavior 57) are stored per link, per algorithm, with their flags. In the dataset every link has two per algorithm: one with the B flag set (eligible for local protection) and one without. The encoding rules in the brief decide which one a path uses.
- A link whose remote node is unknown is held in a pending state, not deleted, and becomes usable when the node arrives. Jalapeno's cleanup pass covers the same problem after the fact; DDTE handles it at write time because GoBMP does not guarantee node-before-link order.

## Prefixes

**Jalapeno**

1. Prefixes that match an SRv6 locator (prefix length equals locator block + node length) are skipped.
2. IPv4 /32 and IPv6 /128 go onto the node's `prefixes` array.
3. IPv4 /30, /31 and IPv6 /126, /127 are treated as point-to-point subnets and skipped.
4. Everything else becomes a prefix vertex with edges in both directions to each advertising node.
5. Duplicate advertisements of the same prefix in the same domain: the re-advertised copy (R flag set, or Level 2 leaking a Level 1 prefix) is dropped when the original exists.

**DDTE rules**

- Store every `ls_prefix` as a Prefix plus one advertisement per (node, prefix), and classify instead of dropping. The classification is a field: `loopback`, `srv6_locator`, `point_to_point`, `other`. Consumers filter by class.
- Reason: the skipped classes are useful. Locators let the computation library check that a uN SID is routable in its algorithm; point-to-point subnets let the identity service map a source address to its first-hop node (the Q4 decision) when an endpoint sits on a routed link.
- Keep re-advertised copies as separate advertisements with their flags (R flag, level, metric). Path computation prefers the original; inter-level leaking is visible in the data instead of hidden.
- In the dataset: 73 locator prefixes (/48), 68 IPv4 /31 and 68 IPv6 /127, 31 IPv4 /32 and 31 IPv6 /128 loopbacks, and 2 others. The count includes Level 1 and Level 2 advertisements of the same prefix, each its own record.

## BGP nodes and peering

**Jalapeno**

1. Sessions are classified from the ASNs in each `peer` message: same ASN is iBGP; otherwise `ebgp_private` (both private, RFC 6996 ranges), `ebgp_public` (both public) or `ebgp_hybrid` (one of each).
2. iBGP sessions create nothing: internal speakers are reached over the IGP.
3. A `bgp_node` is created for each eBGP endpoint, keyed `{router_id}_{asn}`, unless the ASN is the IGP domain's own (`peer_asn` on an `igp_node`).
4. One edge per `peer` message, from local to remote speaker. The reverse edge exists only if the other side also reports through BMP. In the dataset all six IGP-to-external edges point outward only.
5. ip-graph ignores the BGP-LS EPE links (`ls_link` with `protocol_id` 7) and uses `peer` messages only.

**DDTE rules**

- BGP node key is ASN + BGP router ID (brief). Same exclusion: an ASN that belongs to the IGP domain never produces a BGP node.
- BGP peering links come from two sources, merged on (local IP, remote IP): EPE links from BGP-LS, which carry the peer SIDs, and `peer` messages, which carry session state. An EPE link without a session record is usable for computation; a session without EPE data is stored but cannot be used for egress steering, since there is no SID to steer with.
- EPE links name their local node by BGP router ID (`bgp_router_id`), not IS-IS system ID. Resolve it against the merged Node's `router_id`, across both levels.
- In the dataset the four EPE peer node SIDs are MPLS labels (`peer_node_sid` with the V and L flags, for example label 24026), not SRv6 SIDs. v0.1 stores them but cannot use them in an SRv6 carrier. Egress steering to an external AS needs an SRv6 End.X or peer SID; until the lab advertises one, external destinations resolve to the egress node's uN and the egress router's BGP decision does the rest.
- Session direction is kept as reported. A path to an external prefix needs only the outward direction, which is the one BMP reliably gives.
- Session class (iBGP, eBGP private, public, mixed) is a derived attribute, not part of the key, so reclassification never moves a record.

## BGP prefixes

**Jalapeno**

1. Keyed `{prefix}_{len}`, one vertex per prefix.
2. Best path is chosen at ingest: eBGP over iBGP, then shorter AS path; a worse advertisement is not stored.
3. Host routes (/32, /128) from an external origin AS are skipped as loopback re-advertisements.
4. External prefixes attach to the advertising peer's `bgp_node`; iBGP prefixes attach to the originating `igp_node`.
5. If `origin_as` is missing it is taken from the last AS in `as_path`.
6. A withdrawal removes only the advertising peer's edge; the vertex goes when no peer advertises it.

**DDTE rules**

- Keep every advertisement, keyed by prefix + advertising node + peer (and RD for VPN prefixes). Best-path selection is a computation-time choice, not an ingest filter: egress choice, disjoint exits and policy-driven egress all need the losing paths.
- Keep the external host-route filter, as a classification rather than a drop, and record why.
- Derive `origin_as` from `as_path` when missing, and mark it as derived.
- BMP RIB flags (pre- or post-policy, Adj-RIB-In or Loc-RIB) are part of the advertisement. In the dataset all unicast prefixes are pre-policy Adj-RIB-In. When both views exist, computation uses post-policy.
- VPN prefixes (`l3vpn_v4/v6_prefix`, 489 records in the dataset) are stored with RD in the key but not used for v0.1 path computation.

## What carries over to the WP2 manifest

Expected counts the replay test can assert, taken from the export and the rules above:

| Item | Count |
| --- | --- |
| `ls_node` records / Nodes after level merge | 19 / 17 |
| Directed IS-IS links, MT 0 / MT 2 | 54 / 54 |
| IS-IS links without delay | 20 |
| EPE peering links (BGP-LS) | 4 |
| `ls_srv6_sid` records (61 distinct SIDs per router and level; 17 per algorithm 0 and 12 each for 128 to 130 once a router's two levels are merged) | 61 |
| `ls_prefix` records | 273 |
| BGP nodes (Jalapeno's rule) | 7 |
| `peer` records | 52 (12 iBGP) |

WP3 cross-checks against Jalapeno's derived collections only where the rules agree: node count, IGP link count per MT, link endpoints, and uA SIDs per link. Prefix and BGP counts differ by design.

## Lessons worth keeping

- Keys derived from protocol identifiers, never from arrival order. Jalapeno's keys are GoBMP's; DDTE's drop protocol and area so that one router is one Node.
- One writer per store. Several of Jalapeno's fix notes (BGP node fixes, iBGP session fix, IGP sync architecture) trace back to two processors writing related collections at different times.
- Out-of-order arrival is normal. Hold dangling references instead of deleting them.
- Do not lose information at ingest. Most of Jalapeno's filters (locators, point-to-point, best path, re-advertisements) are correct for drawing a map but remove data that a path computation or policy check needs later.
