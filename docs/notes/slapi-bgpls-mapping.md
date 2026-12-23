# Service Layer BGP-LS topology: mapping to the DDTE model

Status: written from one lab capture, for review. It is the input to the SL-API adapter (WP3b part 3). Where the capture does not show something, the text says so.

The source is `lab/datasets/srv6-labs-22/slapi/capture.jsonl`, taken on 2026-12-21 from the route reflector xrd25 with `ddte-collector-slapi`. The comparisons below are against the GoBMP recording in `lab/datasets/srv6-labs-22/gobmp/`, which the GoBMP adapter already maps (`internal/topology/gobmp`). Element keys come from `internal/topology/keys.go` and must come out the same from both adapters.

## 1. What the stream does

Observed in the capture:

- **Framing.** A subscription yields `Start`, data messages, `End`, then live updates. The capture has one dump of 465 data messages between `Start` and `End`.
- **One entry per message.** Every `Data` message holds exactly one entry; the collector never had to split one. The adapter must still accept several entries per message.
- **Update and delete.** Each entry is `UPDATE` or `DELETE`. A delete carries only the element's identifying fields (its descriptors) and no attributes, so the adapter finds the element by key.
- **No end of live updates.** After `End` the stream stays open and carries live changes. Flapping the link between xrd02 and xrd03 produced `DELETE` entries for that link's IPv4 and IPv6 entries and its two point-to-point prefixes, and `UPDATE` entries when it returned. A link is two directed entries, so a flap is reported once per direction, at different times: the first direction's deletes at 05:44:29 and the other's at 05:44:41.
- **Not ready.** Before BGP-LS was up on the router, subscribing returned an `ErrStatus` of `SL_BGPLS_SERVER_NOT_AVAILABLE` six times, about one second apart at first. The collector retries with backoff, and the first successful subscription followed.
- **Order inside the dump.** Nodes first, then mostly links, prefixes and SRv6 SIDs, with some links and prefixes arriving last. The adapter must not depend on the order.
- **Not observed: a restart.** Restarting BGP on the router, several times, with a collector connected, produced no message at all: no `Start`, no error, no dropped connection. Either that restart does not touch the process that serves this stream, or a router-side restart is invisible to a subscriber. The capture cannot say which, and a restart of the process that serves the API was not tried. Consequence for the adapter: it cannot assume a `Start` follows every router-side change, and it needs its own staleness handling (open question 3).

## 2. Identity

| DDTE key part | Service Layer source | Notes |
| --- | --- | --- |
| Domain ID | None in the stream | `InstanceId` is empty (0) in every entry. GoBMP's `domain_id` is also 0 in the recording. The adapter takes the domain ID from configuration (open question 1). |
| IGP router ID | `IsisNodeId.SystemId` | Six bytes, rendered as GoBMP does: hex in three dotted groups, so bytes `00 00 00 00 00 16` give `0000.0000.0016`. `PsnId` is `00` throughout. |
| Level | `Protocol` | `ISIS_L1` and `ISIS_L2`, as GoBMP's protocol IDs 1 and 2. A router in both levels appears twice and is one DDTE node, as in `NodeKey`. `BGP` marks BGP peering links. |
| MT ID | `MtId` in the link, prefix or SID descriptor, `0` when absent | A node carries a list (0 and 2 here), as GoBMP does. |
| Link ends | `LocalIpv4`/`LocalIpv6` and `RemoteIpv4`/`RemoteIpv6` in `LinkDescr` | Raw bytes (4 or 16). Interface IDs come separately in `LinkAttr.LinkLocRemId`. |
| Prefix | `PrefixDescr.Prefix` and `PrefixLength` | Raw bytes. |
| BGP node | `Asn` and `BgpNodeId.RouterId` | For peering (EPE) links. |

## 3. Elements

The right column is the GoBMP field the existing adapter reads, so the mapping can be checked by eye.

**Node** (`Data.Node`)

| Service Layer | GoBMP | Conversion |
| --- | --- | --- |
| `Node.IsisNodeId.SystemId` | `igp_router_id` | as above |
| `Node.Asn` | `asn` | |
| `NodeAttr.NodeName.Name` | `name` | |
| `NodeAttr.LocalIpv4[].RouterId` | `router_id` | bytes to dotted quad |
| `NodeAttr.IsisAreaId[].AreaId` | `area_id` | bytes `49 01 01` to `49.0101` |
| `NodeAttr.SrAlgorithm.Algorithms` | `sr_algorithm` | one byte per algorithm |
| `NodeAttr.Fad[]` | `flex_algo_definition` | algorithm, metric type, calculation type and priority are single bytes; `IncAnyAff` is the include-any list |
| `NodeAttr.NodeMsd[]` | `node_msd` | |
| `NodeAttr.MtId[]` | `mt_id_tlv` | |
| `NodeAttr.Srgb`, `Srlb` | `ls_sr_capabilities`, `sr_local_block` | start label and range |

**Link** (`Data.Link`)

| Service Layer | GoBMP | Conversion |
| --- | --- | --- |
| `LocalNodeDescr`, `RemoteNodeDescr` | `igp_router_id`, `remote_igp_router_id` | |
| `LinkAttr.IgpMetric.Metric` | `igp_metric` | big-endian bytes (three here) to an integer |
| `LinkAttr.MaxBandwidth.Bandwidth` | `max_link_bw_kbps` | a 4-byte IEEE float in bytes per second; multiply by 8 and divide by 1000. The capture's 1 Gbit/s links come out equal to the recording's value. |
| `LinkAttr.LinkLocRemId` | `local_link_id`, `remote_link_id` | |
| `LinkAttr.UniLinkDelay.Delay`, `MinMaxUniLinkDelay`, `UniDelayVar` | `unidir_link_delay`, `unidir_link_delay_min_max`, `unidir_delay_variation` | microseconds; a missing delay is absent, never zero |
| `LinkAttr.Asla[]` | `app_spec_link_attr` | already decoded: `Sabm` is the standard application bit mask, `ExtAdminGroup.Group` the extended admin group, `MinMaxLinkDelay` the delay in that entry. No sub-TLV type numbers to decode. |
| `LinkAttr.Srv6EndXSid[]` | `srv6_endx_sid` | SID bytes, algorithm, behavior and `SidStruct` |
| `LinkAttr.AdjSid[]` | `ls_adjacency_sid` | label |

An IS-IS link entry is one address family: `LocalIpv4`/`RemoteIpv4` for MT 0, `LocalIpv6`/`RemoteIpv6` with MT 2 for IPv6. This matches GoBMP, where an IPv4 and an IPv6 link are separate messages.

**BGP peering link** (`Protocol = BGP`, EPE)

| Service Layer | GoBMP | Conversion |
| --- | --- | --- |
| `Link.LocalNodeDescr` and `RemoteNodeDescr` (`Asn`, `BgpNodeId.RouterId`) | `local_node_asn`, `bgp_router_id`, `remote_node_asn`, `bgp_remote_router_id` | |
| `LinkDescr` addresses | `local_link_ip`, `remote_link_ip` | |
| `LinkAttr.BgpPeerNodeSid[].Sid` | `peer_node_sid.sid` | three bytes, big-endian label |

**Prefix** (`Data.Prefix`)

| Service Layer | GoBMP | Conversion |
| --- | --- | --- |
| `NodeDescr`, `PrefixDescr` | `igp_router_id`, `prefix`, `prefix_len` | |
| `PrefixAttr.Metric.Metric` | `prefix_metric` | |
| `PrefixAttr.Srv6Loc.Metric` | `srv6_locator.metric` | |
| `PrefixAttr.Sid[]` | `prefix_attr_tlvs.ls_prefix_sid` | `LabelIndex` is `prefix_sid`; algorithm as given |
| `PrefixAttr.SrcRouterId.Ipv4Addr` | `prefix_attr_tlvs.source_router_id` | |
| `PrefixAttr.AttrFlags.Flags` | `prefix_attr_tlvs.flags` | a bit field in bytes, not separate booleans |

**SRv6 SID** (`Data.Srv6Sid`)

| Service Layer | GoBMP | Conversion |
| --- | --- | --- |
| `Srv6SidDescr.Srv6Sid` | `srv6_sid` | 16 bytes |
| `Srv6SidAttr.EndPointBehavior` (`EndPointBehavior`, `Algorithm`) | `srv6_endpoint_behavior` (`endpoint_behavior`, `algo`) | |
| `Srv6SidAttr.SidStruct` | `srv6_sid_structure` | block, node, function and argument lengths |

BGP unicast prefixes, L3VPN prefixes and BGP peers are not in this stream. GoBMP stays the source for them, as in the HLD.

## 4. Comparison with the GoBMP recording

This section records the first comparison, made against the original recording of February 2026, which Jalapeno's `ls_srv6_sid` key bug affected and which `srv6-labs-22` no longer holds. `srv6-labs-22` has since been replaced with an export taken the same day as a new capture; its README gives that comparison, in which nodes, links, prefixes and SIDs match one for one.

The comparison script decoded the capture's one dump and matched it against the recording by element key. The capture is from December 2026 and the recording from February 2026.

| Element | Capture | Recording | Same key in both |
| --- | --- | --- | --- |
| Nodes (IS-IS) | 19 | 19 | 19 |
| IS-IS links | 108 | 108 | 108 |
| BGP peering links | 4 | 4 | 4 |
| Prefixes | 273 | 117 | 117 |
| SRv6 SIDs | 61 | 53 | 53 |

For the elements present in both:

- **Same value:** node name, router ID, SR algorithms, Flex-Algo definitions, MSD; link IGP metric and bandwidth (after the conversion above), ASLA entry count; prefix metric, prefix SIDs and locator metric; SID behavior and algorithm; the BGP peering links' addresses and AS numbers. Area ID differs only in how it is written. Not compared: SRGB and SRLB, prefix flags, the prefix source router ID, adjacency SID labels and the SID structure lengths.
- **Different value, because the lab changed:** interface IDs on 80 of the 108 links, End.X SIDs on 41 links, the unidirectional delay, its minimum, maximum and variation on 4 links (a measured value), and the peer node SID labels on the BGP links (24020 against 24022).
- **In the capture only:** 156 prefixes and 8 SRv6 SIDs. The 156 prefixes are all IS-IS Level 2 entries: the point-to-point subnets of the links (54 IPv4 `/31` and 54 IPv6 `/127`) and 14 IPv4 `/32`, 14 IPv6 `/128` and 20 IPv6 `/48` locator prefixes. The 8 SIDs are the locators of xrd15 and xrd16 as Level 1 entries; the recording has them only as Level 2. This note does not establish whether the recording filtered these out, the export dropped them, or the lab configuration changed; the three explanations look the same from the data.
- **In the recording only:** nothing.

## 5. Consequences for the adapter and the parity test

1. **Keys match.** Every node and link in the recording has the same key from the capture, given a configured domain ID of 0, so no key change is needed.
2. **The acceptance test needs a rule for differing values.** The WP3b acceptance says GoBMP replay and Service Layer replay of srv6-labs-22 produce identical graph state apart from fields only one source carries. The two recordings here were taken ten months apart, so attributes that the lab changes (interface IDs, SIDs, measured delay, labels) differ and the capture has extra prefixes. Two ways to make the test meaningful: record both feeds from the router in the same session, or compare keys exactly and compare attributes only on the fields the lab does not change. The first is stronger and needs a GoBMP capture from the same router at the same time (open question 2).
3. **Deletes need the element key from the descriptors alone.** The adapter derives the key from the delete entry's identifying fields, the same as for an update.
4. **Level is part of the entry, not the key.** A node in Level 1 and Level 2 arrives as two entries and one DDTE node; a delete of one level's entry must not remove the node while the other level's entry is still present. The GoBMP adapter has the same rule and the code can be shared.

## 6. Open questions

These go in `docs/open-questions.md` with this note's PR.

1. **Domain ID.** `InstanceId` is 0 in every entry, so the domain ID cannot come from the stream. Proposal: a collector or adapter setting, default 0, which equals the recording's value.
2. **Parity test design.** Whether to take a GoBMP capture from the same router at the same time as a new Service Layer capture, or to compare keys exactly and a fixed list of stable fields on the existing recording.
3. **Silent staleness.** A BGP restart on the router produced nothing on the stream. If a router-side event can leave the stream open and silent while the topology it described is gone, the adapter has no `Start` to mark and sweep on. A restart of the process that serves the API was not tried. Options: a configurable maximum age for an element not refreshed, a periodic resubscribe, or accept the risk for v1.0 and rely on the BMP session for the same data.
4. **Extra prefixes and SIDs.** Whether the 156 prefixes and 8 SIDs belong in the model. The adapter would carry them as it carries the others unless told otherwise; a path computation ignores point-to-point subnets already (`PrefixClass`).
