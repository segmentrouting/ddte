# srv6-labs-22 BGP-LS dataset

A Jalapeno ArangoDB export of the 22-node srv6-labs XRd topology (17 IS-IS routers plus external BGP speakers), taken on 2026-12-22 from the containerlab topology with a Jalapeno that includes the `ls_srv6_sid` key fix (the protocol is part of the key, so a router's Level 1 and Level 2 advertisements of one SID are separate documents). 1,982 GoBMP messages. It replaces the export of early 2026, which had that key bug.

| Path | Contents |
| --- | --- |
| `arango/` | The raw export, one JSON array per collection. The raw collections (`ls_node`, `ls_link`, `ls_prefix`, `ls_srv6_sid`, `peer`, `unicast_prefix_v4/v6`, `l3vpn_v4/v6_prefix`) are GoBMP messages with ArangoDB fields added. The derived collections (`igp_node`, `igpv4_graph`, `igpv6_graph`, `ipv4_graph`, `ipv6_graph`, `bgp_node`, `bgp_prefix_*`) are Jalapeno's processed output, kept as a reference for topology-service tests. |
| `gobmp/` | One JSON Lines file per GoBMP topic, `gobmp.parsed.<topic>.jsonl`: the messages the replay collector publishes. Each is the matching `arango/` record with only `_id`, `_key` and `_rev` removed, in the export's order. The L3VPN topics are GoBMP's `l3vpn_v4` and `l3vpn_v6`; the export calls their collections `l3vpn_v4_prefix` and `l3vpn_v6_prefix`. |
| `slapi/` | Two captures of the IOS XR Service Layer BGP-LS stream (`SLBgplsTopoNotifStream`) from the route reflector xrd25, written by `ddte-collector-slapi -capture`: one JSON Lines record per event, messages as protobuf JSON (bytes are base64). `capture-2026-12-22.jsonl` is one clean dump (`start`, 465 `data` records, `end`) taken within two hours of the export and compared with it below. `capture.jsonl` (2026-12-21) holds one full dump followed by live updates from flapping the link between xrd02 and xrd03; it was taken a day before the export, so interface IDs and measured delays differ (`docs/notes/slapi-bgpls-mapping.md`). Each file keeps one run's records, unedited. |
| `scenarios/` | The TE scenarios, the independent oracle that computes their paths, and the hand-derived carriers. See `scenarios/README.md`. |
| `manifest.yaml` | Message counts per topic and the expected model counts: routers, links per MT, links without delay, EPE links, SIDs per algorithm, BGP nodes and peers. |

Lab values: the ASNs are unallocated; the IPv4 lab prefixes in 6.6.0.0, 9.9.0.0 and 96.1.0.0 fall in allocated address space and are kept as recorded (decided 2026-12-28). They may belong to other entities; DDTE's tests and lab use them purely for testing, and nothing announces or routes them on the internet. The rules for processing the dataset are in the BGP-LS dataset section of the v0.1 brief, `docs/archive/briefs/v0.1.md`.

## Regenerating `gobmp/`

```sh
go run ./lab/tools/arango2gobmp -in lab/datasets/srv6-labs-22/arango -out lab/datasets/srv6-labs-22/gobmp
```

`make test` fails if `gobmp/` differs from what the converter produces, if any message differs from its source record, or if the manifest disagrees with the messages.

The export's record order is not arrival order: timestamps are not monotonic within a collection, and records are not sorted by key. `gobmp/` keeps the export's order and does not sort, so replay exercises the topology service with out-of-order input, which a live feed also produces. The export has only `add` messages; link-down and similar events come from replay scenario files.

## Provenance: two exports

The collections come from two exports of the same lab on 2026-12-22, because Jalapeno's post-processing changes the raw `ls_prefix` collection:

- **`ls_prefix`** is from the first export (13:42 local, GoBMP messages stamped 21:18 UTC), taken before Jalapeno's `igp-graph` deduplication ran. It holds 273 documents. `igp-graph` (`dedupeIGPPrefix`) later deletes the Level 2 copies of prefixes that also appear at Level 1, leaving 117; all 156 deleted documents are real advertisements, present in the Service Layer capture. Raw data for replay has to keep them.
- **Every other collection**, including the derived graphs (`igp_node`, `igpv4_graph`, `igpv6_graph`, `ipv4_graph`, `ipv6_graph`, `bgp_prefix_*`), is from the second export (GoBMP messages stamped 23:50 UTC), taken after the Jalapeno containers were upgraded with the key fix and the collections were cleared and refilled. The derived graphs were built from the deduplicated `ls_prefix`, so they do not describe the 273 prefixes exactly; they are kept only as Jalapeno's output, not as an oracle.

The raw collections other than `ls_prefix` have the same keys in both exports.

## Comparison with the Service Layer capture

`lab/datasets/srv6-labs-22/slapi/capture-2026-12-22.jsonl` is a capture of the Service Layer stream from xrd25 started at 22:05 UTC on 2026-12-22, 47 minutes after the GoBMP messages in the `ls_prefix` export (21:18 UTC) and about 1 hour 45 minutes before the others (23:50 UTC). It holds one clean dump (`start`, 465 `data` records, `end`) and no live updates. `lab/tools/slapicompare/compare.py` matches the two on natural identity (protocol, router IDs, addresses), so it needs no adapter:

```sh
python3 lab/tools/slapicompare/compare.py lab/datasets/srv6-labs-22/slapi/capture-2026-12-22.jsonl lab/datasets/srv6-labs-22/arango
```

| Element | Service Layer | GoBMP | In both | Only one side |
| --- | --- | --- | --- | --- |
| Nodes | 19 | 19 | 19 | none |
| Links (112: 108 IS-IS and 4 BGP) | 112 | 112 | 112 | none |
| Prefixes | 273 | 273 | 273 | none |
| SRv6 SIDs | 61 | 61 | 61 | none |

For every element in both, the compared values agree: node name and ASN; link IGP metric, delay (absent on the same links), maximum bandwidth (4-byte float in bytes per second against kilobits per second, both converted to bits per second), local and remote interface IDs and the number of adjacency SIDs; prefix metric; SID endpoint behavior, locator block length and topology.

Nodes, links, prefixes and SIDs match one for one. The SIDs match because the Jalapeno key fix keeps each router's Level 1 and Level 2 advertisements of a SID as separate documents; before it, the export held one document per SID (Level 2) and the capture had 8 more.


## Converting a new export

```sh
go run ./lab/tools/arangodump2json -in <arangodump directory> -out lab/datasets/srv6-labs-22/arango
```

The raw `arangodump` directory is not committed. The converter keeps each document's bytes and order, skips empty collections and refuses an encrypted dump.
