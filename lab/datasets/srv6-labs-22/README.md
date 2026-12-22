# srv6-labs-22 BGP-LS dataset

A Jalapeno ArangoDB export of the srv6-labs XRd topology: 17 IS-IS routers plus external BGP speakers, about 1,700 GoBMP messages.

| Path | Contents |
| --- | --- |
| `arango/` | The raw export, one JSON array per collection. The raw collections (`ls_node`, `ls_link`, `ls_prefix`, `ls_srv6_sid`, `peer`, `unicast_prefix_v4/v6`, `l3vpn_v4/v6_prefix`) are GoBMP messages with ArangoDB fields added. The derived collections (`igp_node`, `igpv4_graph`, `igpv6_graph`, `ipv4_graph`, `ipv6_graph`, `bgp_node`, `bgp_prefix_*`) are Jalapeno's processed output, kept as a reference for topology-service tests. |
| `gobmp/` | One JSON Lines file per GoBMP topic, `gobmp.parsed.<topic>.jsonl`: the messages the replay collector publishes. Each is the matching `arango/` record with only `_id`, `_key` and `_rev` removed, in the export's order. The L3VPN topics are GoBMP's `l3vpn_v4` and `l3vpn_v6`; the export calls their collections `l3vpn_v4_prefix` and `l3vpn_v6_prefix`. |
| `slapi/` | Two captures of the IOS XR Service Layer BGP-LS stream (`SLBgplsTopoNotifStream`) from the route reflector xrd25. `capture-2026-12-22.jsonl` is one clean dump taken within an hour of `srv6-labs-22-2026-12` and compared with it there; the rest of this entry describes `capture.jsonl`, taken on 2026-12-21, written by `ddte-collector-slapi -capture`: one JSON Lines record per event, messages as protobuf JSON (bytes are base64). It holds one full dump (`start`, 465 single-entry `data` records, `end`) followed by live updates from flapping the link between xrd02 and xrd03 (deletes, then updates). It was taken from the lab as it ran in December 2026, ten months after the recording in `arango/` and `gobmp/`, so the two differ in values the lab changes over time; `docs/notes/slapi-bgpls-mapping.md` lists the differences. The raw run held other records (six `SERVER_NOT_AVAILABLE` retries and a second dump from a second collector process); this file keeps one run's records, unedited and with their original sequence numbers. |
| `scenarios/` | The TE scenarios, the independent oracle that computes their paths, and the hand-derived carriers. See `scenarios/README.md`. |
| `manifest.yaml` | Message counts per topic and the expected model counts: routers, links per MT, links without delay, EPE links, SIDs per algorithm, BGP nodes and peers. |

Lab values: the ASNs are unallocated; the IPv4 lab prefixes in 6.6.0.0, 9.9.0.0 and 96.1.0.0 fall in allocated address space and are kept for now. Revisit before the repository goes public. See `docs/briefs/v0.1.md` for the processing rules.

## Regenerating `gobmp/`

```sh
go run ./lab/tools/arango2gobmp -in lab/datasets/srv6-labs-22/arango -out lab/datasets/srv6-labs-22/gobmp
```

`make test` fails if `gobmp/` differs from what the converter produces, if any message differs from its source record, or if the manifest disagrees with the messages.

The export's record order is not arrival order: timestamps are not monotonic within a collection, and records are not sorted by key. `gobmp/` keeps the export's order and does not sort, so replay exercises the topology service with out-of-order input, which a live feed also produces. The export has only `add` messages; link-down and similar events come from replay scenario files.
