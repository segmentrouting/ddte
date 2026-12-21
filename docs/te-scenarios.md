# TE scenarios: an index of the traffic-engineering cases DDTE is tested against

The scenario set is a list of path requests with the exact answer a correct DDTE must give. Each request is a small traffic-engineering scenario: "send traffic from A to B, under these constraints". This page explains every one in plain terms, so you can read it as a tour of what the WAN TE service does. The files themselves are the contract; this page is only an index.

| Where | What |
| --- | --- |
| `lab/datasets/srv6-labs-22/scenarios/` | 15 scenarios (g01 to g15) on the 22-node lab (17 IS-IS routers named `xrd01`, `xrd02`, and so on). Start with its `README.md` |
| `lab/datasets/srv6-labs-7-node-parallel/scenarios/` | 7 scenarios (p01 to p07) on a 7-router lab with parallel links between routers, which the 22-node lab lacks |
| `requests.json` | the requests: source, destination, intent template, and the headend's declared capabilities |
| `expected_paths.json` | every optimal path for each request. Written by an independent Python oracle that shares no code with DDTE |
| `expected_carriers.json` | the SID list (the "carrier") each request must produce, or the error it must return. Derived by hand, never by a script |
| `docs/briefs/v0.1.md`, section "SRv6 encoding rules" | the numbered rules these scenarios refer to ("rule 3", "rule 6") |

## Words you need

- **Router names.** `xrd03` is a router. A request names a source and a destination router; in the real API an endpoint names an address and DDTE finds the router.
- **Algorithm 0** is plain IGP routing: every router and link, cheapest by IGP metric. **Flex-Algo 128, 129, 130** are routing planes the routers compute themselves, each over only the links whose affinity (a colour mask: 2, 4 and 8) the algorithm admits, and each minimising **delay** (so a link with no measured delay cannot be in them).
- **Intent template.** What the operator or endpoint asks for: which algorithm, which metric to minimise, routers to include or avoid, and filters on **operator attributes**. The attribute used here is `country_codes`: the countries each link physically crosses. It is operator-supplied data, not learned from the network.
- **Fails closed.** A link with no country data is treated as not allowed by a country filter. Missing data never counts as "fine".
- **uN (node SID).** "Go to router X by whatever your own shortest path is." Routers forward it over *all* their equal-cost shortest paths.
- **uA (adjacency SID).** "Cross this one link, owned by router X." Used only when a uN cannot make the routers follow the path.
- **Carrier.** The IPv6 destination address that holds the SID list: a 32-bit block (`fc00:0`, `fc00:1`, `fc00:2` or `fc00:3` for algorithms 0, 128, 129, 130), then up to six 16-bit slots. `fc00:0:8:16::` means "uN of xrd08, then uN of xrd16".
- **Protected or unprotected uA.** A protected uA lets the router repair around a failure with a detour. An unprotected one does not: if the link fails, traffic drops rather than detours.
- **ECMP.** Equal-cost multipath: several shortest paths of the same cost.
- **Exact.** A path that must be followed precisely, not left to the routers. `reservation` means bandwidth is reserved on one specific link. `compliance` means a legal or policy constraint such as sovereignty.
- **Headend capabilities.** What the sending endpoint can do: which SID types it can use (uN, uA) and how many SIDs it can push.

## The 22-node lab (srv6-labs-22)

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

Some pairs of routers here are joined by two links, with different countries or costs. Routers share load across equal-cost parallel links, so parallel links are where uN is not enough.

| Case | Scenario | Answer | Why |
| --- | --- | --- | --- |
| **p01** default-parallel | xrd01 to xrd04, two equal-cost links between xrd01 and xrd05 | one uN: xrd04 | Load sharing across both links is fine for plain routing. |
| **p02** avoid-country-parallel | xrd01 to xrd05, no link may touch BEL | one uA (`fc00:0:e004::`) | The added second link crosses BEL, so the path must use the original link. A uN would let the routers use either, so the carrier pins the allowed one. |
| **p03** exact-parallel | xrd01 to xrd05 with a reservation | one protected uA (`fc00:0:e002::`) | The two equal-cost links make the shortest path not unique, but a reservation sits on one link. The carrier pins it. |
| **p04** default-different-cost | xrd03 to xrd04 over two links of metric 10 and 15 | one uN: xrd04 | They are not equal-cost, so routers take only the cheaper one. One uN is right. |
| **p05** costlier-link-forced | xrd03 to xrd04, no link may cross UKR | one uA (`fc00:0:e004::`) | The cheaper link crosses UKR, so the costlier one (15) must be used, and no uN would ever choose it. |
| **p06** reservation-cheaper-link | xrd03 to xrd04 with a reservation | one protected uA (`fc00:0:e002::`) | The cheaper link is the unique shortest path, but a reservation sits on one link and a uN does not choose among parallel links. |
| **p07** uN-then-uA | xrd02 to xrd04, no link may cross UKR | uN of xrd03, then a uA (`fc00:0:3:e004::`) | The route first follows the routers' shortest path (a uN to xrd03), then must cross the costlier parallel link to xrd04 (a uA). This is the only case that mixes both SID types. |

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

## Not covered yet

- More than six SIDs in one request (no constraint set on these labs needs it), so the SRH path is tested only on a synthetic chain.
- Service SIDs and the factored form of the answer (rules 7 and 9).
- Disjoint backup paths, association group requests and binding SIDs: not part of v0.1.
