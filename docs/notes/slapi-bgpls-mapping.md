# Service Layer BGP-LS topology: mapping to the DDTE model

Status: written from three lab captures. It is the input to the Service Layer decoder (roadmap item 1a). Where the captures do not show something, the text says so.

The sources are `lab/datasets/srv6-labs-22/slapi/capture.jsonl` (2026-12-21) and `capture-2026-12-22.jsonl`, both from the route reflector xrd25, and `lab/datasets/ddte-7-node-xrd/slapi/capture.jsonl` (2026-12-30) from the route reflectors r05 and r06 of the DDTE 7-node lab, all taken with `ddte-collector-slapi`; that dataset's README has the timeline of the third. The comparisons below are against the GoBMP recording in `lab/datasets/srv6-labs-22/gobmp/`, which the GoBMP decoder already maps. Element keys come from `internal/topology/keys.go` and must come out the same from both decoders.

## 1. What the stream does

Observed in the capture:

- **Framing.** A subscription yields `Start`, data messages, `End`, then live updates. The capture has one dump of 465 data messages between `Start` and `End`.
- **One entry per message.** Every `Data` message holds exactly one entry; the collector never had to split one. The adapter must still accept several entries per message.
- **Update and delete.** Each entry is `UPDATE` or `DELETE`. A delete carries only the element's identifying fields (its descriptors) and no attributes. For a link the descriptors are the two node IDs and the interface addresses (and `MtId` for IPv6): the interface IDs (`LinkLocRemId`) are in the attributes, so a link delete does not carry them. A decoder that derives a key from the interface IDs when present computes a different key for the delete than for the update and removes nothing; this is the same bug GoBMP's link withdrawal had (`docs/decisions.md`, 2026-12-30), and the same fix applies: find the stored link with the same nodes, MT and addresses.
- **Repeated deletes.** A delete for an element that is already gone arrives often (a router reports a change as `DELETE`, `UPDATE`, `DELETE` within tens of milliseconds, and the same delete reaches both route reflectors). A delete that matches nothing is a counted no-op, not an error.
- **No end of live updates.** After `End` the stream stays open and carries live changes. Flapping the link between xrd02 and xrd03 produced `DELETE` entries for that link's IPv4 and IPv6 entries and its two point-to-point prefixes, and `UPDATE` entries when it returned. A link is two directed entries, so a flap is reported once per direction, at different times: the first direction's deletes at 05:44:29 and the other's at 05:44:41.
- **Not ready.** Before BGP-LS was up on the router, subscribing returned an `ErrStatus` of `SL_BGPLS_SERVER_NOT_AVAILABLE` six times, about one second apart at first. The collector retries with backoff, and the first successful subscription followed.
- **Changes come in bursts.** In the DDTE 7-node capture (r05 and r06, `lab/datasets/ddte-7-node-xrd/slapi/`) a link, prefix or SID going down or coming back reached the collector at once, the same events within about 5 ms on both routers. A link is two directed entries, one per router, so a link going down is reported twice, 25.7 seconds apart there. Removing a node took about 30 seconds to be reported and then arrived as one burst: deletes of the node's SIDs, prefixes and links (some after the node's own delete), the same entries as updates 2 ms later, and deletes again within 40 ms. Only the last message of each run says what the topology is, so a decoder must apply entries in order and never act on one alone.
- **Order inside the dump.** Nodes first, then mostly links, prefixes and SRv6 SIDs, with some links and prefixes arriving last. The adapter must not depend on the order.
- **Not observed: a restart.** Restarting BGP on the router, several times, with a collector connected, produced no message at all: no `Start`, no error, no dropped connection. Either that restart does not touch the process that serves this stream, or a router-side restart is invisible to a subscriber. The capture cannot say which, and a restart of the process that serves the API was not tried. The restart in the DDTE 7-node capture did the same: no `Start`, `End`, error or disconnect on either stream, which stayed open and went on carrying later events. Consequence for the decoder: it cannot assume a `Start` follows every router-side change, and it needs its own liveness handling (section 6, decision 3).

## 2. Identity

| DDTE key part | Service Layer source | Notes |
| --- | --- | --- |
| Domain ID | `InstanceId.Identifier`, the BGP-LS identifier | Empty (0) in every entry of all three captures; GoBMP's `domain_id` is also 0 in the recordings. The decoder takes it from the message, and a per-source setting may override it; 0 when absent. GoBMP's decoder reads its `domain_id` the same way, so both give one value for one network (section 6, decision 1). |
| IGP router ID | `IsisNodeId.SystemId` | Six bytes, rendered as GoBMP does: hex in three dotted groups, so bytes `00 00 00 00 00 16` give `0000.0000.0016`. `PsnId` is `00` throughout. |
| Level | `Protocol` | `ISIS_L1` and `ISIS_L2`, as GoBMP's protocol IDs 1 and 2. A router in both levels appears twice and is one DDTE node, as in `NodeKey`. `BGP` marks BGP peering links. |
| MT ID | `MtId` in the link, prefix or SID descriptor, `0` when absent | A node carries a list (0 and 2 here), as GoBMP does. The value holds the MT ID in its low 12 bits and flag bits above them: node attributes of two Level 1 nodes in the 22-node capture carry `16386` (0x4002), which is MT 2 with the A flag, where GoBMP gives `mt_id: 2, a_flag: true`. Both decoders mask the MT ID to the low 12 bits (`& 0x0FFF`) wherever they read one. |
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
| `NodeAttr.MtId[]` | `mt_id_tlv` | masked to the low 12 bits |
| `NodeAttr.Srgb`, `Srlb` | `ls_sr_capabilities`, `sr_local_block` | start label and range |

**Link** (`Data.Link`)

| Service Layer | GoBMP | Conversion |
| --- | --- | --- |
| `LocalNodeDescr`, `RemoteNodeDescr` | `igp_router_id`, `remote_igp_router_id` | |
| `LinkAttr.IgpMetric.Metric` | `igp_metric` | big-endian bytes (three here) to an integer |
| `LinkAttr.MaxBandwidth.Bandwidth` | `max_link_bw_kbps` | a 4-byte IEEE float in bytes per second; multiply by 8 and divide by 1000. The capture's 1 Gbit/s links come out equal to the recording's value. |
| `LinkAttr.LinkLocRemId` | `local_link_id`, `remote_link_id` | in the attributes, so absent from a delete |
| `LinkAttr.UniLinkDelay.Delay`, `MinMaxUniLinkDelay`, `UniDelayVar` | `unidir_link_delay`, `unidir_link_delay_min_max`, `unidir_delay_variation` | microseconds; a missing delay is absent, never zero. The stream sends `UniDelayVar{}` (a zero) where GoBMP leaves the field out, and a prefix `Metric` of 0 the same way; the parity test treats absent and zero as equal for these two fields, which nothing reads. The delay's anomalous flag (`0x80`) is kept in the decoder's record and not carried further, because the normalized link has no field for it. |
| `LinkAttr.Asla[]` | `app_spec_link_attr` | already decoded: `Sabm` is the standard application bit mask with its bytes in reverse of the wire order (`00 00 00 10` is the Flex-Algo bit, where GoBMP's mask is `10 00 00 00`), so the decoder reverses them, `ExtAdminGroup.Group` the extended admin group (bit 0 is the least significant bit), with no legacy admin group, which only GoBMP has, `MinMaxLinkDelay` the delay in that entry. No sub-TLV type numbers to decode. |
| `LinkAttr.Srv6EndXSid[]` | `srv6_endx_sid` | SID bytes, algorithm, behavior and `SidStruct` |
| `LinkAttr.AdjSid[]` | `ls_adjacency_sid` | label |

An IS-IS link entry is one address family: `LocalIpv4`/`RemoteIpv4` for MT 0, `LocalIpv6`/`RemoteIpv6` with MT 2 for IPv6. This matches GoBMP, where an IPv4 and an IPv6 link are separate messages.

**BGP peering link** (`Protocol = BGP`, EPE)

| Service Layer | GoBMP | Conversion |
| --- | --- | --- |
| `Link.LocalNodeDescr` and `RemoteNodeDescr` (`Asn`, `BgpNodeId.RouterId`) | `local_node_asn`, `bgp_router_id`, `remote_node_asn`, `bgp_remote_router_id` | |
| `LinkDescr` addresses | `local_link_ip`, `remote_link_ip` | the IPv4 pair if present, else the IPv6 pair; one family per entry. `LinkDescr.LocalId` and `RemoteId`, if non-zero, are the interface IDs when `LinkAttr.LinkLocRemId` is absent. |
| `LinkAttr.BgpPeerNodeSid[].Sid` | `peer_node_sid.sid` | a big-endian label: four bytes in the captures, and a three-byte value is masked to 20 bits |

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

`srv6-labs-22` holds a GoBMP export and a Service Layer capture taken within two hours of each other (`capture-2026-12-22.jsonl`, 22:05 UTC against the export's 21:18 and 23:50). `lab/tools/slapicompare/compare.py` matches them on natural identity, and its result, recorded in the dataset's README, is that nodes (19), links (112: 108 IS-IS and 4 BGP), prefixes (273) and SRv6 SIDs (61) match one for one, with no element on one side only; the figures count what GoBMP stores, which includes its BGP speakers and sessions. For every element in both, the compared values agree: node name and ASN; link IGP metric, delay (absent on the same links), maximum bandwidth, interface IDs and number of adjacency SIDs; prefix metric; SID endpoint behavior, locator block length and topology.

The decoder's parity test (`internal/topology/sldecode`, `TestParityWithGoBMP`) compares the normalized elements the two decoders give for that pair. Both give 17 IS-IS nodes, 108 IS-IS links, 4 EPE links, 143 prefixes, 273 prefix advertisements and 53 SRv6 SID elements, with the same keys and the same values for the fields in decision 2. The 19 nodes and 112 links above are these plus what only GoBMP reports: 2 BGP nodes. Exactly 13 elements are in the GoBMP result only: 5 BGP speakers and 8 peering links that exist only because of a BGP session. The Service Layer carries no BGP sessions, so a stream-fed topology has none of them, and nothing in path computation reads them. The earlier figure of 61 SIDs is not reproduced by the parity test, which finds 53 SID elements on both sides.

An earlier comparison, against a recording of February 2026, showed 156 more prefixes and 8 more SIDs in the capture and different interface IDs, End.X SIDs and delays. That recording was taken before a Jalapeno key fix that keeps each router's Level 1 and Level 2 advertisements of a SID as separate documents, and it is no longer in the repository; the differences were the lab changing and the fix, not the Service Layer stream.

The DDTE 7-node capture (`lab/datasets/ddte-7-node-xrd/slapi/`) has 7 nodes, 40 IS-IS links (each in MT 0 and MT 2), 79 prefixes and 21 SRv6 SIDs per router, all Level 2, and no GoBMP recording. The generated `lab/datasets/ddte-7-node` dataset is not that lab's data: its interface IDs and point-to-point addresses differ, and none of its 40 link keys are the capture's.

## 5. Consequences for the adapter and the parity test

1. **Keys match.** Every node, link, prefix and SID in the GoBMP export has the same key from the same-hour capture, with the domain ID taken from the message (0), so no key change is needed. The registry shares link keys, so if the keys ever differ, the decoders change, not the key.
2. **Parity compares keys and what path computation reads.** The test compares element keys exactly and, for each element, the fields the computation reads: node name, router IDs, algorithms and Flex-Algo definitions, SIDs with behavior, structure, algorithm and the B flag, IGP and TE metrics, delays, ASLA affinity, bandwidths, MT, and prefixes with flags and algorithm. It does not compare hashes, timestamps, the reporting router, peer fields or next hops (decision 2).
3. **Deletes need the element from the descriptors alone.** For a node, prefix or SID the key follows from the descriptors. For a link the interface IDs are missing, so the decoder finds the stored link by nodes, MT and addresses, as the GoBMP adapter does for its withdrawals.
4. **Level is part of the entry, not the key.** A node in Level 1 and Level 2 arrives as two entries and one DDTE node; a delete of one level's entry must not remove the node while the other level's entry is still present. One normalizer serves both decoders, so the rule is written once. Level 1 deletes are not covered by a capture: neither lab capture of deletes has a Level 1. The decoder's tests cover them with entries built or cloned in the test and named as such (`TestSyntheticLevel1...`).
5. **Order and repetition.** Entries are applied in the order received, and a repeated or unmatched delete is counted and does nothing. A change that arrives as `DELETE`, `UPDATE`, `DELETE` ends at the last message; a consumer that recomputes after every entry would act on states that never lasted, so a burst is applied as one batch.

## 6. Decisions

These were open questions in this note's first version. The maintainer decided them for item 1a; `docs/decisions.md` records them.

1. **Domain ID.** From the message's BGP-LS identifier (`InstanceId.Identifier`; GoBMP's `domain_id`), overridable per source, 0 when absent. Both decoders give the same value.
2. **Parity test.** Compares element keys and the fields in section 5, point 2, using the same-hour pair for `srv6-labs-22` as the baseline.
3. **Liveness.** gRPC keepalives, and a periodic full resubscribe per source (default 15 minutes) whose `Start` and `End` mark and sweep under the hold-down, so it cannot flap the topology. The time since each source's last `End` is exported. The captures show a restart of BGP on a route reflector sends nothing; they do not show what a restart of the process that serves the API does.
4. **Extra prefixes and SIDs.** None remain: the current export matches the capture one for one (section 4).
