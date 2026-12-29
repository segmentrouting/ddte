# ddte-7-node

A 7-router IS-IS SRv6 dataset **generated** from a containerlab topology, not recorded. It mirrors the DDTE 7-node lab of [srv6-labs](https://github.com/segmentrouting/srv6-labs/tree/main/2-use-case-topologies/ddte), which runs Cisco XRd routers; here the routers are generic. They are named `r01` to `r07` (router N is `rN`, as `xrdN` is in the XRd lab) and the dataset names no vendor. It is the Compose stack's default dataset: the laptop option of the quickstart.

```
                  r02--r03--r04
                 /   \\  /    \
       h1 -- r01       X      r07 -- h2
                 \   / \\     /
                  \_r05__r06_/
```

| Path | Contents |
| --- | --- |
| `topology.yaml` | The lab's containerlab topology: 7 routers, 2 hosts (`ddte.role: host`), 10 router links (r02 and r06 are joined by two). The generator reads only node names, the host label and link endpoints |
| `params.yaml` | Flex-Algo 128 (delay, include-any red) and 129 (IGP metric, include-any green), link delays and affinities, and the hosts' networks |
| `gobmp/` | One JSON Lines file per GoBMP topic, written by the generator |
| `manifest.yaml` | Expected counts, computed from the topology |
| `scenarios/` | Six TE scenarios from h1 to h2, with the oracle's paths and the hand-derived carriers (see `../srv6-labs-22/scenarios/README.md`) |

Affinity is a bit mask: red is 2, green is 4. Delays are 10 us, except 50 us on both r02-r06 links, r05-r04 and r05-r06. Every IGP metric is 1, so plain routing prefers three hops, and the lowest-delay route (r01 r02 r03 r04 r07, 40 us) is four. The hosts' networks are `fc00:0:101:1::/64` (h1, behind r01) and `fc00:0:107:1::/64` (h2, behind r07). Router `N` has the loopback `fc00:0:N::1` and the SIDs `fc00:<k>:N::`, as in the XRd lab.

Regenerate after changing either input (a test fails if the committed files are stale):

```
go run ./lab/tools/gendataset \
    -topology lab/datasets/ddte-7-node/topology.yaml \
    -params lab/datasets/ddte-7-node/params.yaml \
    -out lab/datasets/ddte-7-node
```

The message format is described in `../srv6-labs-7-node/README.md`.
