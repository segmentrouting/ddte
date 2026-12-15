# srv6-labs-7-node-parallel

The 7-router dataset of `../srv6-labs-7-node/` with a **second link between xrd01 and xrd05**, so that parallel links can be tested: `srv6-labs-22` has none. It is generated, not recorded.

| Path | Contents |
| --- | --- |
| `topology.yaml` | `../srv6-labs-7-node/topology.yaml` with one more link (Gi0-0-0-3 on both routers), listed before the original so it gets the lower link ID (xrd01 link 2; the original is link 3) and rule 10 prefers it |
| `params.yaml` | The 7-node parameters, with the xrd01-xrd05 overrides written per interface so both parallel links match. Both links have the same metric and delay |
| `gobmp/`, `manifest.yaml` | Generated, as for the 7-node dataset; `make test` fails if they are stale |
| `golden/` | Three golden requests, the operator attributes (country codes per link: the maintainer's lists for the 7-node lab, and an invented one for the added link, which also crosses BEL), the oracle's output and the hand-derived carriers. The oracle is `../srv6-labs-22/golden/oracle.py`; see that directory's README |

Regenerate after changing an input:

```
go run ./lab/tools/gendataset \
    -topology lab/datasets/srv6-labs-7-node-parallel/topology.yaml \
    -params lab/datasets/srv6-labs-7-node-parallel/params.yaml \
    -out lab/datasets/srv6-labs-7-node-parallel
```
