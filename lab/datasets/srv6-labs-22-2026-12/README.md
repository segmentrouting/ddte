# srv6-labs-22-2026-12 BGP-LS dataset

A second Jalapeno ArangoDB export of the 22-node srv6-labs XRd topology, taken on 2026-12-22 from a fresh Jalapeno install (13:42 local time, the dump's modification time) and the containerlab 22-node topology. It exists beside `srv6-labs-22`, which stays the regression dataset for the TE scenarios, so that a Service Layer capture taken within an hour of this export can be compared with it.

| Path | Contents |
| --- | --- |
| `arango/` | The export in the layout of `srv6-labs-22/arango/`: one JSON array per non-empty collection, converted from the `arangodump` directory by `lab/tools/arangodump2json` with each document's bytes and order unchanged. It also holds `ls_node_edge`, a collection the older Jalapeno did not have, and no empty collections. |
| `gobmp/` | One JSON Lines file per GoBMP topic, produced by `lab/tools/arango2gobmp` from `arango/`, as for `srv6-labs-22`. |
| `manifest.yaml` | Message counts per topic and the model counts the tests check. |

There are no scenarios for this dataset yet.

## How it differs from `srv6-labs-22`

Compared by document key:

| Collection | srv6-labs-22 | This dataset | Note |
| --- | --- | --- | --- |
| `ls_node`, `ls_link`, `ls_srv6_sid` | 19, 112, 53 | 19, 112, 53 | Same keys |
| `ls_prefix` | 117 | 273 | The 117 are all present; 156 more |
| `peer` | 48 | 52 | 4 more |
| `unicast_prefix_v4`, `unicast_prefix_v6` | 302, 551 | 412, 564 | The old keys are all present |
| `l3vpn_v4_prefix`, `l3vpn_v6_prefix` | 201, 288 | 201, 288 | Same counts, but only 163 and 24 keys in common |

The IGP model (17 routers, 54 + 54 directed links, 20 without delay, 4 EPE links, the SIDs, 7 BGP nodes) is the same as in `srv6-labs-22`. The 156 extra `ls_prefix` records match the 156 extra prefixes the Service Layer capture of 2026-12-21 had over `srv6-labs-22`.

## Comparison with the Service Layer capture

`lab/datasets/srv6-labs-22/slapi/capture-2026-12-22.jsonl` is a capture of the Service Layer stream from xrd25 started at 22:05 UTC on 2026-12-22, 47 minutes after the GoBMP messages in this export (21:18 UTC). It holds one clean dump (`start`, 465 `data` records, `end`) and no live updates. `lab/tools/slapicompare/compare.py` matches the two on natural identity (protocol, router IDs, addresses), so it needs no adapter:

```sh
python3 lab/tools/slapicompare/compare.py lab/datasets/srv6-labs-22/slapi/capture-2026-12-22.jsonl lab/datasets/srv6-labs-22-2026-12/arango
```

| Element | Service Layer | GoBMP | In both | Only one side |
| --- | --- | --- | --- | --- |
| Nodes | 19 | 19 | 19 | none |
| Links (112: 108 IS-IS and 4 BGP) | 112 | 112 | 112 | none |
| Prefixes | 273 | 273 | 273 | none |
| SRv6 SIDs | 61 | 53 | 53 | 8 only in Service Layer |

For every element in both, the compared values agree: node name and ASN; link IGP metric, delay (absent on the same links), maximum bandwidth (4-byte float in bytes per second against kilobits per second, both converted to bits per second), local and remote interface IDs and the number of adjacency SIDs; prefix metric; SID endpoint behavior, locator block length and topology.

The 8 SIDs only in the Service Layer capture are the Level 1 copies of xrd15's and xrd16's four locator SIDs (`fc00:0:`, `fc00:1:`, `fc00:2:` and `fc00:3:`). Those two routers run IS-IS Level 1 and Level 2 and advertise each SID at both levels. The export holds each of them once, with `protocol_id` 2: the `ls_srv6_sid` document key is `<domain>_<router ID>_<SID>` and has no protocol, so a Level 1 and a Level 2 advertisement of the same SID share one key, and the later write replaced the earlier. (`ls_prefix` keys include the protocol, and the export holds both levels of those prefixes.) So the data is GoBMP's, but the ArangoDB store merged two messages that the Service Layer stream keeps apart. Whether GoBMP itself sent both is not confirmed; the live GoBMP test (v0.1 exit item 1) can show it. Until then the replay files for this dataset, which are derived from the export, are missing those 8 messages.

The older capture, `capture.jsonl` (2026-12-20), has the same 19 nodes, 112 links, 273 prefixes and 61 SIDs by identity, but compared with this export the local and remote interface IDs differ on 88 of the 112 links and the delay on 4 links. Compared with `srv6-labs-22` it also differs on 156 prefixes, and on the interface IDs of 80 links and the delay of 4 links. Interface IDs and measured delays change between deployments of the lab, so a comparison is only meaningful for two feeds taken in the same session, as this one was.

## Regenerating

```sh
go run ./lab/tools/arangodump2json -in <arangodump directory> -out lab/datasets/srv6-labs-22-2026-12/arango
go run ./lab/tools/arango2gobmp -in lab/datasets/srv6-labs-22-2026-12/arango -out lab/datasets/srv6-labs-22-2026-12/gobmp
```

The raw `arangodump` directory is not committed.
