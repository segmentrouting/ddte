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

## Regenerating

```sh
go run ./lab/tools/arangodump2json -in <arangodump directory> -out lab/datasets/srv6-labs-22-2026-12/arango
go run ./lab/tools/arango2gobmp -in lab/datasets/srv6-labs-22-2026-12/arango -out lab/datasets/srv6-labs-22-2026-12/gobmp
```

The raw `arangodump` directory is not committed.
