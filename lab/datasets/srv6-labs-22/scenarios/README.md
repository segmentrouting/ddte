# TE scenarios for srv6-labs-22

These were first called the golden path requests; the name was dropped because it told a new reader nothing. The index in `docs/te-scenarios.md` explains each scenario.

Fifteen path requests with the paths and carriers a correct implementation returns. WP4's library tests, WP6's API tests and the XRd nightly all use them. They are the contract for path computation and encoding, so changes need the maintainer's approval.

| File | What it is | Who writes it |
| --- | --- | --- |
| `requests.json` | The requests: source, destination, a constraint profile (algorithm, optimisation metric, include and avoid nodes, operator-attribute filters, exactness) and the headend's declared capabilities. Each carries `covers`, the encoding rules it exercises | by hand |
| `operator_attributes.json` | The operator attribute the requests use: `country_codes`, a list of ISO 3166-1 alpha-3 codes per link (user-added data, not collected), and its values | by hand |
| `oracle.py` | An independent oracle (Python 3 and networkx) that reads the raw ArangoDB export (or, with `--format gobmp`, a generated dataset's GoBMP files) and `requests.json`. The generated dataset `srv6-labs-7-node-parallel` uses this same script | by hand |
| `expected_paths.json` | For each request, every optimal path and the one rule 10 chooses (the first listed), with the per-hop costs and the shortest-path costs between every pair of positions on the chosen path | **the oracle**; CI re-runs it and fails on any difference |
| `expected_carriers.json` | The carrier each request must produce, or the expected error; each entry repeats its request's source and destination | **by hand, never by a script**; only the maintainer approves changes |
| `requirements.txt` | networkx, pinned with hashes | by hand |

## Why this is not circular

The oracle shares no code with `pkg/` or `internal/` and runs none of it. It reads the raw export, not `gobmp/`, so it also cross-checks the conversion. It applies the ingest rules of `docs/notes/jalapeno-graph-mapping.md` on its own: Level 1 and Level 2 records are one router, the IPv6 topology is used, affinity comes from the ASLA with the Flex-Algo application bit, a missing delay is absent (a link without one cannot be used by a delay computation), and delays stay in microseconds.

The carriers are derived by hand from the oracle's paths, the SIDs in `gobmp/` and the encoding rules in `docs/briefs/v0.1.md`. `internal/dataset/scenarios_test.go` then checks, without Python, that:

- every hop the oracle reports is a link in `gobmp/` with that cost;
- the chosen path is first by rule 10;
- every SID in a carrier exists in `gobmp/`, in the carrier's algorithm, and the carrier packs to the address written beside it;
- following the carrier through the chosen path, as the routers would, ends at the destination, and each uN segment is a shortest path (the only one, when the path must be exact);
- a uA is used only for a hop no uN can express, and is unprotected only under a compliance constraint;
- the carrier has the fewest SIDs that work;
- an expected error is earned: `NO_PATH` only when the oracle finds none, `CAPABILITY_INSUFFICIENT` only when the path needs a mode the headend lacks.

## Running the oracle

```sh
python3 -m venv /tmp/oracle-venv
/tmp/oracle-venv/bin/pip install --require-hashes -r requirements.txt
/tmp/oracle-venv/bin/python -I oracle.py --format arango --export ../arango --requests requests.json \
    --attributes operator_attributes.json --out expected_paths.json
```

Review the diff before committing a changed `expected_paths.json`.

## Request semantics

- **Source and destination are routers.** A carrier ends with the destination's uN, or with the uA of the last hop (the node that owns it decapsulates and forwards the inner packet out of the link). Service SIDs (rule 9) are not part of these requests. For requests that need only one uN in an algorithm (rule 1) the carrier is valid from any source; the source in `requests.json` only gives the oracle a path to compute.
- **`algorithm`** is 0 or a Flex-Algo. A Flex-Algo's topology comes from its definition: its member routers, the links whose affinity matches `include_any` (a bit mask), and its metric type. In this dataset all three minimise delay, so links without a delay are not in them.
- **`metric`** (`igp`, `delay` or the algorithm's own) may differ from the algorithm's only for algorithm 0: the path is optimised for delay, but the routers still forward by IGP metric, so the carrier needs waypoints.
- **`avoid`, `include`, `where`.** `where` filters nodes or links by an operator attribute. For a list such as `country_codes`, `within` keeps elements whose every value is in the given set and `excludes` keeps those with no value in it. An element without the attribute is excluded (fail closed).
- **`exact`**: `reservation` (use the protected uA) or `compliance` (use the unprotected uA). Either requires every segment to be the only shortest path, and no hop over parallel links (a reservation sits on one link).
- **A uN segment is safe** only if the path is a shortest path between its ends and every equal-cost shortest path also satisfies the request's constraints, because a router forwards a uN it does not own over all of them.
- **`covers`** names the rules a request exercises. `scenarios_test.go` fails if a rule loses its coverage.

## Not covered

- **Rule 3, parallel links**, which srv6-labs-22 lacks: see `../../srv6-labs-7-node-parallel/scenarios/`.
- **Rule 8 by SID depth.** No constraint set on this dataset needs more than six SIDs, so the depth limit cannot be reached. Rule 8 is covered through the headend's declared uSID modes instead.
- Rules 7 and 9, and the factored half-carrier form.
