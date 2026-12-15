# srv6-labs-7-node-parallel

The 7-router dataset of `../srv6-labs-7-node/` with **two pairs of parallel links**, so that parallel links can be tested: `srv6-labs-22` has none. It is generated, not recorded.

| Path | Contents |
| --- | --- |
| `topology.yaml` | `../srv6-labs-7-node/topology.yaml` with two more links. xrd01-xrd05: Gi0-0-0-3 on both, listed before the original so it gets the lower link ID (xrd01 link 2; the original is link 3) and rule 10 prefers it. xrd03-xrd04: Gi0-0-0-2 on xrd03 and Gi0-0-0-3 on xrd04, appended at the end |
| `params.yaml` | The 7-node parameters, with the overrides for the two pairs written per interface. The xrd01-xrd05 links have the same metric and delay (equal cost: ECMP). The added xrd03-xrd04 link has IGP metric 15 against 10, so it is not ECMP |
| `gobmp/`, `manifest.yaml` | Generated, as for the 7-node dataset; `make test` fails if they are stale |
| `scenarios/` | Seven TE scenarios, the operator attributes (country codes per link: the maintainer's lists for the 7-node lab, and invented ones for the two added links), the oracle's output and the hand-derived carriers. The oracle is `../srv6-labs-22/scenarios/oracle.py`; see that directory's README |

Regenerate after changing an input:

```
go run ./lab/tools/gendataset \
    -topology lab/datasets/srv6-labs-7-node-parallel/topology.yaml \
    -params lab/datasets/srv6-labs-7-node-parallel/params.yaml \
    -out lab/datasets/srv6-labs-7-node-parallel
```
