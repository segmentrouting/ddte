# TE scenarios

The TE scenarios are the test cases that define DDTE's path computation. Each is one request on a known network ("send traffic from A to B, under these constraints") with the one correct answer written down in advance: the SID list DDTE must return, or the error it must refuse with. DDTE's library tests, its API tests and, later, the XRd nightly run every scenario, and CI fails if any answer changes. They are the contract for path computation and encoding, so changes to the expected answers need the maintainer's approval.

This page is for developers and reviewers. How DDTE chooses between uN and uA SIDs, in general, is described in the [DDTE HLD](../../../../docs/ddte-hld.md#how-ddte-turns-a-path-into-sids); this page shows those rules on two lab networks, case by case, and explains how the expected answers are produced and checked. Nothing here needs to be run by hand: to run the tests, `make test` runs steps 2 to 4 of "How a case is checked" below, `make test-integration` (with a Postgres and a NATS) runs step 5, and step 1, the oracle, runs in its own CI workflow. The [quickstart](../../../../docs/quickstart.md) is where you run DDTE yourself.

These were first called the golden path requests; the name was dropped because it told a new reader nothing.

## The networks

The scenarios run on two lab networks, held as recorded or generated topology data, not on live routers. Both come from the public [srv6-labs](https://github.com/segmentrouting/srv6-labs/tree/main/2-use-case-topologies/xrd) containerlab topologies, which use Cisco XRd virtual routers, so the routers are named `xrd01`, `xrd02` and so on.

- **The 22-node lab** (`lab/datasets/srv6-labs-22/`, this dataset): the 22-node srv6-labs topology, 17 IS-IS routers plus external BGP speakers, recorded from a running lab as BGP-LS data. 15 scenarios, g01 to g15.
- **The 7-node parallel-link lab** (`lab/datasets/srv6-labs-7-node-parallel/`): a generated network based on srv6-labs' 7-node topology, in which two pairs of routers are joined by two links each. The 22-node lab has no parallel links. 7 scenarios, p01 to p07.

- **The DDTE 7-node lab** (`lab/datasets/ddte-7-node/`): a generated network that mirrors the srv6-labs DDTE 7-node lab, with generic router names `r01` to `r07` and two hosts. 6 scenarios, d01 to d06, in `../../ddte-7-node/scenarios/`. They run from h1 to h2 (`fc00:0:101:1::2` to `fc00:0:107:1::2`); the oracle and the library tests compute from r01 to r07, the routers the hosts hang off.

The labs number their addresses after their routers: router `xrdN` has the loopback `fc00:0:N::1` and the uSID `N`. The SID lists below are easy to read for that reason, but the numbering is the labs' choice, not something DDTE requires.

## Terms used below

- **Router names.** `xrd03` is a router. A scenario names a source and a destination router; in the real API an endpoint names an address, and DDTE finds the router that advertises it.
- **Algorithm 0** is plain IGP routing: every router and link, cheapest by IGP metric. **Flex-Algo 128, 129 and 130** are routing planes the routers compute themselves, each over only the links whose affinity (a colour mask: 2, 4 and 8 in these labs) the algorithm admits, and each minimising **delay**, so a link with no measured delay cannot be in them.
- **Intent template.** DDTE's name for a TE intent, a term from the DDTE draft: a named, operator-defined set of constraints for computing a path. It says which algorithm to compute in, which metric to minimise, which routers to include or avoid, and which filters to apply to **operator attributes**. A router headend asks for one by SR Policy color; a host names it. Its expressions are written in CEL ([the CEL environment](../../../../docs/design/intent-templates.md)). The operator attribute used here is `country_codes`, the countries each link physically crosses, which the operator supplies; it is not learned from the network.
- **Fail closed.** When the data a constraint needs is missing, the element is excluded, not allowed: missing data never counts as "fine". For example, a link with no country data does not pass a country filter.
- **uN (node SID).** "Go to router X by whatever your own shortest path is." Routers forward it over *all* their equal-cost shortest paths.
- **uA (adjacency SID).** "Cross this one link, owned by router X." DDTE uses a uA only where no sequence of uNs would make the routers' own shortest-path forwarding follow the computed path: to cross a link that is on no shortest path, or to pick one of several equal-cost links.
- **Carrier.** The IPv6 destination address that holds the SID list: a 32-bit block, then up to six 16-bit slots. In these labs the blocks are `fc00:0`, `fc00:1`, `fc00:2` and `fc00:3` for algorithms 0, 128, 129 and 130, and each router's uSID is its number, so `fc00:0:8:16::` means "uN of xrd08, then uN of xrd16".
- **Protected or unprotected uA.** A protected uA lets the router repair around a failure with a detour. An unprotected one does not: if the link fails, traffic drops rather than detours.
- **ECMP.** Equal-cost multipath: several shortest paths of the same cost.
- **Exact.** A requirement that traffic follow one specific path, link by link, instead of being spread by the routers over equal-cost paths; in RFC 9256's terms, an explicit path. Two kinds appear here: `reservation`, where bandwidth is reserved on specific links, so traffic must use exactly those links, and `compliance`, a legal or policy constraint such as sovereignty.
- **Headend capabilities.** What the sending endpoint can do: which SID types it can use (uN, uA) and how many SIDs it can push.

## The 22-node lab (srv6-labs-22)

Each row is one test case: the request, the answer DDTE must give, and why that answer is correct.

| Case | Scenario | Answer | Why |
| --- | --- | --- | --- |
| **g01** default-igp | xrd01 to xrd18, no special requirements | one uN: xrd18 (`fc00:0:18::`) | Natural routing: the routers' own shortest path (xrd01, xrd03, xrd18) is the path, so one SID is enough. This is the common case. |
| **g02** default-igp-ecmp | xrd01 to xrd09, two equal-cost routes | one uN: xrd09 | Either route is fine, and the routers share load. The oracle names one path by a fixed tie-break (rule 10) so tests are repeatable, but the answer does not depend on it. |
| **g03** flex-128 | xrd18 to xrd16 in Flex-Algo 128 | one uN in the 128 block (`fc00:1:16::`) | Asking for a Flex-Algo is a broad intent ("the colour-2, low-delay plane"). The routers already compute it, so DDTE sends one uN and does nothing explicit. This is "natural routing first". |
| **g04** flex-129 | xrd09 to xrd03 in Flex-Algo 129 | one uN (`fc00:2:3::`) | Same, colour 4. |
| **g05** flex-130 | xrd09 to xrd04 in Flex-Algo 130 | one uN (`fc00:3:4::`) | Same, colour 8. |
| **g06** lowest-latency | xrd02 to xrd16, minimise delay in plain IGP | two uNs: xrd08, then xrd16 | The lowest-delay path (xrd02, xrd04, xrd08, xrd16) is not the IGP-cheapest one, so a single uN would send traffic the wrong way. DDTE adds a waypoint (xrd08) that forces the routers' shortest paths to follow the delay-best route. This is the "compress the path to the fewest uN waypoints" rule. |
| **g07** include-node | xrd01 to xrd18, must pass through xrd15 | two uNs: xrd15, then xrd18 | "Include a router" becomes a waypoint. |
| **g08** avoid-node | xrd01 to xrd18, must avoid xrd03 | two uNs: xrd16, then xrd18 | "Avoid a router" removes it from the graph; the best remaining path needs a waypoint to steer around it. |
| **g09** operator-attribute | xrd03 to xrd04, minimise delay, every link's countries must be in POL, UKR, ROM, FRA | one uN: xrd04 | The delay-best route goes through xrd06, but the xrd04 to xrd06 link has no country data, so the filter removes it (fails closed). The direct link (delay 100) is the best route left, and the routers' own shortest path to xrd04 follows it, so one uN suffices. |
| **g10** uA-hop-off-shortest-path | xrd03 to xrd04 in Flex-Algo 130, avoiding xrd06 | one uA: the xrd03 link to xrd04 (`fc00:3:e004::`) | With xrd06 avoided, the only path is the direct link, but it is not the routers' shortest path (delay 100 against 15 through xrd06). A uN to xrd04 would send traffic through xrd06 anyway, so the carrier names the link explicitly. This is the first case where a uA is necessary. |
| **g11** uA-unprotected | g10's path, reached by a sovereignty rule instead: every link's countries must be POL, UKR or ROM (the xrd06 links touch FRA), with compliance exactness | one **unprotected** uA (`fc00:3:e005::`) | The same path as g10, but compliance forbids the repair detour a protected uA would allow (it could leave the allowed countries). So it is the unprotected uA: safer for policy, at the cost of no local repair. |
| **g12** uA-exact-across-ecmp | xrd03 to xrd15 in Flex-Algo 128, avoiding xrd07, with a bandwidth reservation | one **protected** uA (`fc00:1:e00a::`) | The direct link and the route through xrd07 tie (delay 50 each), and xrd07 is avoided. A uN would let the routers pick either of the tied routes, but a reservation is on one specific link. So the carrier pins the link. Reservations use the protected uA. |
| **g13** capability-insufficient | g10 again, from a headend that declares only uN | error `CAPABILITY_INSUFFICIENT` | The only correct encoding needs a uA, which this endpoint cannot use. DDTE refuses. It never sends a shorter or approximate path. |
| **g14** no-path-affinity | xrd01 to xrd18 in Flex-Algo 129 | error `NO_PATH` | No link on any route carries colour 4, so this plane has no path from xrd01. |
| **g15** no-path-missing-delay | xrd01 to xrd09, minimise delay | error `NO_PATH` | The links into xrd09 have no measured delay. A missing delay is absent, not zero, so they cannot be used for a delay-optimised path. An IGP path exists, but the request was for a delay-optimised one. |

## The parallel-link lab (srv6-labs-7-node-parallel)

The parallel-link lab's request and answer files are in `../../srv6-labs-7-node-parallel/scenarios/`; its oracle is the one in this directory.

Two pairs of routers here are joined by two links each: xrd01 and xrd05 by two links of equal cost, and xrd03 and xrd04 by links of IGP metric 10 and 15, with different countries. Routers share load across equal-cost parallel links, so parallel links are where uN is not enough.

| Case | Scenario | Answer | Why |
| --- | --- | --- | --- |
| **p01** default-parallel | xrd01 to xrd04, two equal-cost links between xrd01 and xrd05 | one uN: xrd04 | Load sharing across both links is fine for plain routing. |
| **p02** avoid-country-parallel | xrd01 to xrd05, no link may touch BEL | one uA (`fc00:0:e004::`) | The added second link crosses BEL, so the path must use the original link. A uN would let the routers use either, so the carrier pins the allowed one. |
| **p03** exact-parallel | xrd01 to xrd05 with a reservation | one protected uA (`fc00:0:e002::`) | The two equal-cost links make the shortest path not unique, but a reservation sits on one link. The carrier pins it. |
| **p04** default-different-cost | xrd03 to xrd04 over two links of metric 10 and 15 | one uN: xrd04 | They are not equal-cost, so routers take only the cheaper one. One uN is right. |
| **p05** costlier-link-forced | xrd03 to xrd04, no link may cross UKR | one uA (`fc00:0:e004::`) | The cheaper link crosses UKR, so the costlier one (15) must be used, and no uN would ever choose it. |
| **p06** reservation-cheaper-link | xrd03 to xrd04 with a reservation | one protected uA (`fc00:0:e002::`) | The cheaper link is the unique shortest path, but a reservation sits on one link and a uN does not choose among parallel links. |
| **p07** uN-then-uA | xrd02 to xrd04, no link may cross UKR | uN of xrd03, then a uA (`fc00:0:3:e004::`) | The route first follows the routers' shortest path (a uN to xrd03), then must cross the costlier parallel link to xrd04 (a uA). This is the only case that mixes both SID types. |

## The DDTE 7-node lab (ddte-7-node)

Delays are 10 us except 50 us on both r02-r06 links, r05-r04 and r05-r06; every IGP metric is 1. Flex-Algo 128 is the delay plane over every link; 129 is the IGP-metric plane over the six links with affinity 6.

| Case | Scenario | Answer | Why |
| --- | --- | --- | --- |
| **d01** plain | r01 to r07, no special requirements | one uN: r07 (`fc00:0:7::`) | Three routes tie at three hops; the routers share load. |
| **d02** low-delay | r01 to r07, minimise delay | uN r03, then r07 (`fc00:0:3:7::`) | r01 r02 r03 r04 r07 is 40 us, against 70 us for the three-hop routes, but it is four IGP hops, so it needs a waypoint. |
| **d03** flex-128 | r01 to r07 in Flex-Algo 128 | one uN (`fc00:1:7::`) | The routers already compute the same 40 us route. |
| **d04** avoid-r05 | r01 to r07, avoiding r05 | uN r02, then r07 (`fc00:0:2:7::`) | A uN to r07 would let the routers also use r05. |
| **d05** flex-129 | r01 to r07 in Flex-Algo 129 | one uN (`fc00:2:7::`) | The green plane's shortest path is r01 r02 r06 r07. |
| **d06** avoid-r06 | r01 to r07, avoiding r06 | uN r04, then r07 (`fc00:0:4:7::`) | A uN to r07 would let the routers also use r06. |

## What the scenarios cover, by traffic-engineering service

| Service | Cases |
| --- | --- |
| Natural routing (no explicit path) | g01, g02, g03, g04, g05, p01, p04 |
| Lowest latency | g06, g09, g15 |
| Include or avoid specific routers | g07, g08, g10, g12 |
| Sovereignty and other operator attributes | g09, g11, p02, p05, p07 |
| Guaranteed bandwidth (reservation) | g12, p03, p06 |
| Choosing between parallel links | p02, p03, p05, p06, p07 |
| Refusing instead of approximating | g13, g14, g15 |

## How a case is checked

1. The independent oracle (`lab/datasets/srv6-labs-22/scenarios/oracle.py`) recomputes every path from the raw data; CI fails if `expected_paths.json` differs.
2. `internal/dataset/scenarios_test.go` checks that the hand-derived carriers are consistent with the data: every SID exists, a carrier packs to its address, a uN segment really is a shortest path, a uA is used only where needed, and the SID list is the shortest that works.
3. `pkg/compute.TestScenarios` runs every request through DDTE's own library (constraint engine, solver and encoder) and compares with both. All 22 pass.
4. `internal/teagent.TestScenariosThroughAPI` sends every request through the Endpoint API, as a session request and as a unary one, against a real gRPC server, and compares the carriers. All 22 pass, both ways. In the nightly XRd lab they will go through real routers.
5. `internal/teagent.TestAgentAgainstThePlatform` (the `integration (postgres)` CI job) runs the requests of both datasets through the agent against the real platform: the replay collector publishes the dataset to NATS, the platform stores it in Postgres, and the agent follows its topology feed and registry. It then withdraws a link through the collector and checks that only the session that depends on it is told.

Changes to `expected_carriers.json` need the maintainer's approval, because it is the definition of "correct".

## Files

The rule numbers the scenarios cite ("rule 3", "rule 6") are the encoding rules, numbered as in the DDTE HLD.

| File | What it is | Who writes it |
| --- | --- | --- |
| `requests.json` | The requests: source, destination, an intent template (algorithm, optimisation metric, include and avoid nodes, operator-attribute filters, exactness) and the headend's declared capabilities. Each carries `covers`, the encoding rules it exercises | by hand |
| `operator_attributes.json` | The operator attribute the requests use: `country_codes`, a list of ISO 3166-1 alpha-3 codes per link (user-added data, not collected), and its values | by hand |
| `oracle.py` | An independent oracle (Python 3 and networkx) that reads the raw ArangoDB export (or, with `--format gobmp`, a generated dataset's GoBMP files) and `requests.json`. The generated dataset `srv6-labs-7-node-parallel` uses this same script | by hand |
| `expected_paths.json` | For each request, every optimal path and the one rule 10 chooses (the first listed), with the per-hop costs and the shortest-path costs between every pair of positions on the chosen path | **the oracle**; CI re-runs it and fails on any difference |
| `expected_carriers.json` | The carrier each request must produce, or the expected error; each entry repeats its request's source and destination | **by hand, never by a script**; only the maintainer approves changes |
| `requirements.txt` | networkx, pinned with hashes | by hand |

## Why this is not circular

The oracle shares no code with `pkg/` or `internal/` and runs none of it. It reads the raw export, not `gobmp/`, so it also cross-checks the conversion. It applies the ingest rules of `docs/notes/jalapeno-graph-mapping.md` on its own: Level 1 and Level 2 records are one router, the IPv6 topology is used, affinity comes from the ASLA with the Flex-Algo application bit, a missing delay is absent (a link without one cannot be used by a delay computation), and delays stay in microseconds.

The carriers are derived by hand from the oracle's paths, the SIDs in `gobmp/` and the encoding rules in the [DDTE HLD](../../../../docs/ddte-hld.md#how-ddte-turns-a-path-into-sids). `internal/dataset/scenarios_test.go` then checks, without Python, that:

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

## Not covered yet

- **Rule 3 on parallel links** cannot be tested on srv6-labs-22, which has none; the parallel-link lab's cases (p01 to p07, above) cover it.
- **Rule 8 by SID depth.** No constraint set on this dataset needs more than six SIDs, so the depth limit cannot be reached. Rule 8 is covered through the headend's declared uSID modes instead.
- Rules 7 and 9, and the factored half-carrier form.
- Disjoint backup paths, association group requests, weighted segment lists and binding SIDs: not part of v0.1. Scenarios for them come with DDTE's v1.0 features (roadmap 21).
