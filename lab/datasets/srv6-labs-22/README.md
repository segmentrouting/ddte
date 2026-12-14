# srv6-labs-22 BGP-LS dataset

A Jalapeno ArangoDB export of the srv6-labs XRd topology: 17 IS-IS routers plus external BGP speakers, about 1,700 GoBMP messages.

| Path | Contents |
| --- | --- |
| `arango/` | The raw export, one JSON array per collection. The raw collections (`ls_node`, `ls_link`, `ls_prefix`, `ls_srv6_sid`, `peer`, `unicast_prefix_v4/v6`, `l3vpn_v4/v6_prefix`) are GoBMP messages with ArangoDB fields added. The derived collections (`igp_node`, `igpv4_graph`, `igpv6_graph`, `ipv4_graph`, `ipv6_graph`, `bgp_node`, `bgp_prefix_*`) are Jalapeno's processed output, kept as a reference for topology-service tests. |
| `gobmp/` | Created in WP2: one JSON Lines file per GoBMP topic, as the replay collector publishes them. |
| `manifest.yaml` | Created in WP2: message counts per topic and expected model counts. |

Lab values: the ASNs are unallocated; the IPv4 lab prefixes in 6.6.0.0, 9.9.0.0 and 96.1.0.0 fall in allocated address space and are kept for now. Revisit before the repository goes public. See `docs/briefs/v0.1.md` for the processing rules.
