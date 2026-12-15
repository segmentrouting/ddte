# srv6-labs-7-node

A 7-router IS-IS SRv6 dataset **generated** from a containerlab topology, not recorded. It is the generator's fixture and the smallest dataset the topology service and path computation can be tested against by hand.

| Path | Contents |
| --- | --- |
| `topology.yaml` | The containerlab topology (7 XRd routers, 9 links). The generator reads only node names and link endpoints. The `startup-config` files it names are not in this repository |
| `params.yaml` | What a topology file cannot say: Flex-Algo definitions, link metrics, delays, affinities and one link with no delay |
| `gobmp/` | One JSON Lines file per GoBMP topic, written by the generator. The BGP topics are empty files, because the generator models the IGP only |
| `manifest.yaml` | Expected counts, computed from the topology and not from the messages |

Regenerate after changing either input (a test fails if the committed files are stale):

```
go run ./lab/tools/gendataset \
    -topology lab/datasets/srv6-labs-7-node/topology.yaml \
    -params lab/datasets/srv6-labs-7-node/params.yaml \
    -out lab/datasets/srv6-labs-7-node
```

`../srv6-labs-7-node-parallel/` is this network with a second xrd01-xrd05 link, for testing parallel links.

The same tool builds larger datasets for scale tests, with no topology file: `-synthetic ring:<n>` or `-synthetic grid:<rows>x<cols>`.

## What the generated messages look like

- IS-IS Level 2, one area. Router `N` (its position in the sorted node names, starting at 1) has IGP ID `0000.0000.000N`, router ID `10.0.<N>`, and SIDs `fc00:<k>:<N>::`, where `<k>` is the algorithm's block: 0 for algorithm 0, then 1, 2, ... for the Flex-Algos in `params.yaml` order. As in `srv6-labs-22`, the digits of `N` are read as hex.
- Each link is reported by both ends, in IPv4 (MT0) and IPv6 (MT2): four `ls_link` messages per link. MT2 messages carry two uA SIDs per algorithm (one with the B flag).
- Delay, affinity and bandwidth are written the way XRd writes them: `unidir_link_delay` plus the ASLA sub-TLVs 1115 (delay), 1088 and 1173 (affinity), with the Flex-Algo application bit. **A link with no delay, or no affinity, carries none of it.**
- Every prefix class appears: IPv4 and IPv6 loopbacks, one SRv6 locator per algorithm, and a /31 and a /127 per link, advertised by both ends.
- Timestamps start at `params.yaml`'s `timestamp` and advance a microsecond per message, so output depends only on the inputs.
- Hashes (`router_hash`, `peer_hash`, `local_node_hash`) are MD5 hex of a made-up string. They are consistent inside a dataset but are not what GoBMP computes.
- No SR-MPLS fields (SRGB, adjacency and prefix SIDs) and no BGP data.
