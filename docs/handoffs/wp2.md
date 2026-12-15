# WP2 handoff: dataset and replay collector

WP2 is delivered as four stacked pull requests. This file has one section per pull request and is extended as each lands.

| PR | Contents | Status |
| --- | --- | --- |
| 2a | The dataset as GoBMP JSON Lines, the manifest, `internal/dataset`, the converter | merged (#6) |
| 2b | Replay collector | merged (#7) |
| 2c | Generator | merged (#8) |
| 2d | Scenario table and Python oracle | this PR |

## 2a: dataset and manifest

### What was built

- `lab/datasets/srv6-labs-22/gobmp/`: nine files, `gobmp.parsed.<topic>.jsonl`, 1,691 messages in all. Each record is the matching `arango/` record with only `_id`, `_key` and `_rev` removed.
- `lab/datasets/srv6-labs-22/manifest.yaml`: message counts per topic and the expected model counts.
- `internal/dataset`: `StripArangoFields` and `Convert` (conversion), `Topics`/`Subject`/`FileName`, the manifest types and loader, `EachMessage`, and `ComputeModel`, which derives the model counts from the messages.
- `lab/tools/arango2gobmp`: the converter, so `gobmp/` is reproducible.
- The dataset README documents the files, the regeneration command and the order rule.

### Acceptance criteria (the 2a part of WP2)

| Criterion | Evidence |
| --- | --- |
| 22-node dataset in GoBMP format | `gobmp/`, nine files |
| With an expected-counts manifest | `manifest.yaml`; `TestManifestMatchesDataset` checks topic counts and every model count against the messages |
| Strips only `_id`, `_key`, `_rev`; original order; timestamps as recorded | `TestGoBMPFilesMatchArangoExport` compares every message with its source record, in order, including the key order inside each record |
| Reproducible | `TestConvertIsReproducible` re-runs the converter and compares bytes with the committed files |
| Manifest counts from the ingest-rules note | They match. I computed each count from the raw export independently first (including the SIDs per algorithm, which the note does not list), and all agree with the note |

CI on PR #6: `lint, test, build` passed, and `api (buf, generated code)` was skipped by the path filter because nothing under `api/` changed, as designed.

I checked that these tests fail when they should: a wrong manifest count, a changed value in one message, and two keys swapped within one message each fail.

### Decisions the brief did not specify

- **File names follow GoBMP's topic names, not the Arango collection names.** GoBMP's own README lists `gobmp.parsed.l3vpn_v4` and `gobmp.parsed.l3vpn_v6`; the export calls the collections `l3vpn_v4_prefix` and `l3vpn_v6_prefix`. The brief's "one file per GoBMP topic" settles it, but the brief's contents list uses the collection names.
- **Order is the export's order.** Your answer to the order question. Timestamps are not monotonic in any collection (for example 57 inversions in `ls_link`, 105 in `unicast_prefix_v6`) and records are not sorted by key, so the export's order is not arrival order and cannot be recovered.
- **The converter preserves key order and number text exactly.** It walks each object's top-level keys and keeps the raw values, then compacts whitespace. A decode into a Go map would reorder keys.
- **SIDs per algorithm come from `srv6_endpoint_behavior.algo`**, not from the address block. The two agree (`fc00:0` is 0, `fc00:1` is 128, `fc00:2` is 129, `fc00:3` is 130).
- **The model counts live in `internal/dataset/model.go`**, implemented from the note's counting rules and sharing nothing with the topology service, so the manifest is an independent check on it.
- **New dependency: `gopkg.in/yaml.v3`** (MIT and Apache-2.0), to read `manifest.yaml`. I treated it as a small dependency rather than a major one. Say if you disagree.
- **The `arango/ENCRYPTION` file is not converted.** It holds the text `none` and is an `arangodump` artifact.

### Not done

- The replay collector, the generator, and the scenario table and oracle: 2b, 2c and 2d.
- `lab/datasets/srv6-labs-7-node/topology.yaml` is still untracked; it is the generator's fixture, so it will be committed with 2c.

### Findings for later pull requests

- **GoBMP publishes to a JetStream stream named `goBMP`, on subjects `gobmp.parsed.<topic>`** (GoBMP README). A plain core-NATS subscriber that falls behind loses messages, so the replay collector should publish through JetStream with acknowledgements, or at a rate a core subscriber can follow. This is for 2b.
- **The export has only `add` messages.** There are no deletes to replay, so link-down scenarios have to be synthesized.
- **The 7-node `topology.yaml` has a subnet mismatch**: `ipv4-subnet: 172.20.6.0/24` but node addresses in `172.20.5.x`. It does not affect the generator, but containerlab will probably reject it.

### Open questions

None for 2a. Decisions you made on the WP2 plan are recorded in `docs/open-questions.md`.

## 2b: replay collector

### What was built

- `cmd/dsdn-replay`: publishes a dataset directory to NATS JetStream, one message per JSON Lines record, on `gobmp.parsed.<topic>`.
- `internal/replay`: the `Publisher` and `Clock` interfaces, the `Replayer`, scenario loading and playback, configuration, the JetStream publisher, and a system clock. `replay.go` and `scenario.go` import no NATS code.
- `internal/dataset/edit.go`: `SetStringField`, which replaces one top-level string value and keeps key order, number text and every other value byte for byte. Re-stamping and scenario events use it.

### Usage

```
go run ./cmd/dsdn-replay -nats-url nats://127.0.0.1:4222 \
    -dataset lab/datasets/srv6-labs-22/gobmp -rate 2000 -restamp -scenario flap.yaml
```

Flags: `-nats-url`, `-dataset`, `-rate` (messages per second, 0 is unthrottled), `-loops` (0 is until stopped), `-restamp`, `-scenario`, `-tls-ca`, `-tls-cert`, `-tls-key`, `-config`. Each also reads `DSDN_REPLAY_<NAME>` from the environment and a key of the same name in the YAML config file. Precedence is flag, then environment, then file.

A scenario file lists timed events. Each republishes the dataset messages whose top-level fields equal `match`, with `action` set to `add` or `del`:

```yaml
events:
  - at: 10s              # offset from the end of the first pass
    topic: ls_link
    action: del
    match: {local_link_ip: 10.1.1.124, remote_link_ip: 10.1.1.125}
  - at: 20s
    topic: ls_link
    action: add
    match: {local_link_ip: 10.1.1.124, remote_link_ip: 10.1.1.125}
```

### Acceptance criteria (the 2b part of WP2)

| Criterion | Evidence |
| --- | --- |
| Publishes each file to GoBMP's subject | `TestPublishesEveryMessageOnItsSubjectInOrder`: all 1,691 messages, byte-identical to the files, in the dataset's order, on `gobmp.parsed.<topic>`. A run against a real JetStream server also stored 1,691 messages in stream `goBMP` |
| Publish rate | `TestRatePacesEveryMessage` (200 msg/s gives a 5 ms wait per message); rate 0 never waits |
| Loop | `TestLoops`; `TestLoopForeverStopsWhenContextEnds` |
| Re-stamp timestamps to the current time | `TestRestampChangesOnlyTheTimestamp`: the stamp is the clock's time at publish and no other field changes |
| Scenario files, such as a link down and back up | `TestScenarioLinkDownThenUp`: waits 5 s, publishes the recorded link with `del`, waits 3 s, publishes it with `add`, whatever order the file lists them in. Also: an event that matches nothing fails, validation errors, the scenario plays once when looping |
| No network and no sleeps in unit tests | A fake publisher and a fake clock; `make test` needs no NATS |

I also ran the collector against a throwaway `nats:2.11 -js` container on loopback. The first run created the stream (`gobmp.>`) and stored 1,691 messages plus 2 scenario messages; a second run found the stream and published to it. That run found a bug the unit tests missed: `-restamp` swallowed the next argument because it was registered as a value flag. It is fixed, and `TestBareRestampFlagIsTrueAndDoesNotTakeTheNextArgument` covers it. There is no automated test of the real publisher in this PR, as agreed: WP3's integration test and the e2e lab cover it.

CI on PR #7: `lint, test, build`, `e2e (preflight)` and `changes` passed; `api (buf, generated code)` was skipped by the path filter because nothing under `api/` changed.

### Decisions the brief did not specify

- **JetStream with acknowledgements, not core NATS.** GoBMP publishes to a stream named `goBMP` on `gobmp.>`. A core subscriber that falls behind loses messages, which would make a replay silently incomplete. Each publish waits for the stream's acknowledgement, which also paces the replay. If the stream is missing the collector creates it with GoBMP's name and subject, and never changes an existing one.
- **Scenario format** (above) is my proposal. Events are generic (any topic, `match` on top-level fields) so a node-down or prefix withdrawal needs no new code. `match` compares decoded values and cannot match nested fields. An event that selects no message is an error, so a typo cannot pass silently. Offsets run from the end of the first pass of the dataset, and the scenario plays once even when looping.
- **A "down" is the recorded message with `action: del`.** The export holds only `add` messages, so this is synthesized; the message is otherwise unchanged, key order included. I have not checked that this is exactly what GoBMP sends for a withdrawn link; the 3b gnmic capture and any live GoBMP capture should confirm it.
- **Security defaults follow `AGENTS.md`.** The collector refuses a non-loopback NATS URL unless TLS is configured (`-tls-ca`, plus `-tls-cert` and `-tls-key` for mTLS), and logs a warning for plaintext loopback. It never logs credentials. It does not support NATS user/password or token authentication yet.
- **New dependency: `github.com/nats-io/nats.go`** (Apache-2.0), named in the tech stack. It brings `nkeys` and `nuid` (Apache-2.0), `klauspost/compress` (BSD-3-Clause, MIT and Apache-2.0 files) and `golang.org/x/crypto` (BSD-3-Clause).
- **Flags use the standard library `flag` package.** Config precedence is a small table in `config.go`, so a setting is declared once.

### Not done

- The generator, and the scenario table and oracle: 2c and 2d.
- The gnmic-capture replay mode, which belongs to WP3b.
- Pacing is per message, not per recorded time gap. Replaying at the original arrival timing is not possible anyway, because timestamps are not monotonic in the export.

### Open questions

- Does the lab need NATS username/password or token auth on the replay collector's connection, or is mTLS enough?
- Please confirm `action: del` on a recorded `ls_link` message is what the topology adapter (WP3) should treat as a link withdrawal.

## 2c: generator

### What was built

- `lab/generator`: reads a containerlab topology file (or builds a synthetic ring or grid) plus a parameters file, and produces the nine GoBMP topic files and a manifest. It uses no clock and no randomness, so output depends only on the inputs.
- `lab/tools/gendataset`: the command line. `-topology <file> | -synthetic ring:<n> | grid:<r>x<c>`, `-params <file>`, `-out <dir>`.
- `lab/datasets/srv6-labs-7-node/`: your `topology.yaml` (committed unchanged), a `params.yaml` I wrote, the generated `gobmp/` and `manifest.yaml` (135 messages), and a README that describes the shape of the generated messages.
- `internal/replay` gained a test that the generated dataset replays.

### The parameters schema (my proposal; please review)

```yaml
dataset: srv6-labs-7-node        # manifest name; default is the topology's name
asn: 100000                      # default 100000
isis_area: "49.0001"             # default
timestamp: 2026-01-01T00:00:00Z  # first message; default as shown
sid_block: fc00                  # first 16 bits of every SID; default fc00
msd: 10
algorithms:                      # Flex-Algo definitions; algorithm 0 always exists
  - {id: 128, metric_type: 1, include_any: [2]}
defaults: {metric: 10, delay_us: 10, bandwidth_bps: 1000000000, affinity: 0}
links:                           # overrides; endpoints are "node" or "node:interface"
  - {endpoints: ["xrd02", "xrd03"], delay_us: 500, affinity: 2}
  - {endpoints: ["xrd04", "xrd07"], no_delay: true}
```

Affinity and `include_any` values are bit masks, as in `srv6-labs-22`. A value that is not set is absent in the output: `no_delay: true` (or no `delay_us` anywhere) removes the delay, and `affinity: 0` means no affinity, never an advertised zero. Unknown keys, a bandwidth that is not a whole number of kbps, duplicate algorithms, and an override that matches no link or several links are errors.

### Acceptance criteria (the 2c part of WP2)

| Criterion | Evidence |
| --- | --- |
| Generator produces a dataset from a containerlab topology file | `TestSevenNodeManifestMatchesItsMessages`; `TestCommittedSevenNodeDatasetIsReproducible` |
| Plus parameters (algorithms, delays, operator attributes) | `TestAffinityAndDelayEncoding`, `TestNodeCarriesAlgorithmsAndFlexAlgoDefinitions`, `TestMissingDelayIsAbsentNotZero`, `TestParallelLinksNeedInterfacesToBeOverridden`, `TestSIDsAreUniqueAndPerAlgorithm` |
| Larger synthetic topologies for scale tests | `TestSyntheticTopologiesAgreeWithDerivedCounts` (ring of 40, grid of 6x7) |
| Has its own expected-counts manifest | The generator computes the manifest from the topology. Tests compare it with `dataset.ComputeModel` and `dataset.TopicCounts`, which count the messages, so each checks the other |
| Output is faithful to GoBMP's shape | `TestGeneratedFieldsExistInTheRecordedDataset`: no top-level field appears that `srv6-labs-22` does not have. `TestEveryLinkIsReportedBothWaysInBothTopologies` |
| Reproducible | The committed 7-node files are regenerated and compared byte for byte; `TestGenerateIsDeterministic` |
| The replay collector can publish it | `TestGeneratedDatasetReplays` |

I checked that the tests fail when they should: ignoring `no_delay`, and changing a default delay in `params.yaml` without regenerating, each fail several tests.

CI on PR #8: `lint, test, build`, `e2e (preflight)` and `changes` passed; `api (buf, generated code)` was skipped by the path filter because nothing under `api/` changed.

### Decisions the brief did not specify

- **The generator models the IGP only.** The BGP topics (`peer`, `unicast_prefix_v4/v6`, `l3vpn_v4/v6`) are written as empty files so the replay collector, which expects all nine, works unchanged. BGP peering and EPE links are not generated.
- **IS-IS Level 2, one area, both MT0 and MT2.** The 22-node data has both levels; one level is enough for the generator's purpose, and the Node key is independent of level. Both topologies are generated because the 22-node data reports each link in both.
- **No SR-MPLS fields.** The generated network is SRv6 only, so there is no SRGB and no adjacency or prefix SIDs. Node MSD is type 1 with a configurable value, as in the recorded data.
- **Addressing is derived**, not configurable: router `N` gets IGP ID `0000.0000.<N>` and router ID `10.0.x.y`; link `n` in file order gets IPv4 `10.1.x.y/31` and IPv6 `2001:db8:1:<n>::/127`. Local link IDs count per node in order of first use. A node's number is its position in the sorted node names, so it does not depend on the file's order.
- **Delay and affinity are symmetric** (the same in both directions of a link). Asymmetric values would need a `reverse:` override; I left that out until a test needs it.
- **Router and node hashes are MD5 of made-up strings**, not GoBMP's algorithm. Nothing in the note keys on them; the topology service derives keys from IGP IDs and link IDs.
- **`isis_links_without_delay` counts messages**, as the 22-node manifest does: one link with no delay gives 4 (two directions times two topologies).
- **The 7-node topology file has 9 links, not 8** as I said earlier. The subnet typo you fixed was the only problem I found in it.
- **No new dependencies.** `gopkg.in/yaml.v3` was already in.

### Not done

- The scenario table and oracle: 2d. They run on `srv6-labs-22`, not on this dataset, as the brief says.
- Generated BGP data; asymmetric link values; Level 1 or multi-area output.

### Open questions

- Is the params schema right, in particular bit-mask affinities and `no_delay` as an explicit flag? Both follow the recorded data; please say if you would rather write affinity as named bits.
- Do you want `7-node-config/*.cfg` in the repository, for the XRd nightly? If you add them I will check them for credentials first. The generator does not need them.

## 2d: scenario table and Python oracle

**Stop for your review.** Nothing in WP4 should depend on these files until you have approved the requests, the two `expected_carriers.json` files and the decisions below.

### What was built

- `lab/datasets/srv6-labs-22/scenarios/`: 15 requests, `operator_attributes.json`, the oracle `oracle.py`, its output `expected_paths.json`, the hand-derived `expected_carriers.json`, `requirements.txt` (networkx 3.6.1 with hashes; BSD-3-Clause, no required dependencies) and a README that explains each file.
- `lab/datasets/srv6-labs-7-node-parallel/`: a generated dataset (your 7-node topology plus a second xrd01-xrd05 link) with its own `scenarios/` of three requests. It exists because srv6-labs-22 has no parallel links. The oracle reads either dataset: `--format arango` for the raw export, `--format gobmp` for generated files.
- `internal/dataset/scenarios_test.go`: Go consistency tests over both datasets, no Python needed.
- `.github/workflows/scenario-oracle.yml`: a job per dataset that re-runs the oracle from the hash-pinned requirements and fails on any diff. It runs on pull requests touching either dataset's inputs, on pushes to main, weekly and on demand.
- `docs/briefs/v0.1.md`: rule 9 rewritten and rule 2 clarified (see decisions 2 and 4).

`expected_carriers.json` in both datasets is **derived by me by hand**; no script writes it. Each entry names its request's `source` and `destination` (a test checks they match `requests.json`). For the rule 1 requests the source does not matter: a single uN in the algorithm is valid from anywhere in it. Those are the files I most need you to read.

### Country codes

Country codes are **user-added data on links** (a list per link), not data on routers, as in your `add_meta_data.py`. I used its ISO alpha-3 codes and its lists for the 7-node links. For srv6-labs-22, which your script does not cover, I invented a country per router and a list per link (two codes, or your list where the same router pair exists in the 7-node network). Two filters work on them: `within` (every country must be in the allowed set: a sovereignty constraint) and `excludes` (no country may be in the forbidden set). A link with no country data fails both (fail closed). The xrd04-xrd06 link of srv6-labs-22 deliberately has none, to test that. Where your script gives two different lists for one link (02-06 in one direction, 06-02 in the other) I used the first.

### The requests

**srv6-labs-22**

| ID | Request | Carrier (hand-derived) | Covers |
| --- | --- | --- | --- |
| g01 | xrd01 to xrd18, default IGP | uN18 | rule 1 |
| g02 | xrd01 to xrd09, default IGP, two equal-cost paths | uN09 | rules 1, 10 |
| g03 | xrd18 to xrd16, Flex-Algo 128 | uN16 | rule 1 |
| g04 | xrd09 to xrd03, Flex-Algo 129 | uN03 | rule 1 |
| g05 | xrd09 to xrd04, Flex-Algo 130 | uN04 | rule 1 |
| g06 | xrd02 to xrd16, lowest latency | uN08, uN16 | rule 2 |
| g07 | xrd01 to xrd18, include xrd15 | uN15, uN18 | rule 2 |
| g08 | xrd01 to xrd18, avoid xrd03 | uN16, uN18 | rule 2 |
| g09 | xrd03 to xrd04, lowest latency, only POL, UKR, ROM and FRA links (xrd04-xrd06 has no data, so it is excluded) | uN04 | operator attribute, missing data |
| g10 | xrd03 to xrd04, Flex-Algo 130, avoid xrd06 | uA (link 3, protected) | rules 3 (hop off the shortest path), 5 |
| g11 | the same path through a sovereignty constraint (only POL, UKR, ROM), compliance | uA (link 3, unprotected) | rules 3, 6, operator attribute |
| g12 | xrd03 to xrd15, Flex-Algo 128, avoid xrd07, reservation | uA (link 5, protected) | rules 3 (exact across ECMP), 6 |
| g13 | the path of g10 from a headend that declares uN only | `CAPABILITY_INSUFFICIENT` | rule 8 |
| g14 | xrd01 to xrd18, Flex-Algo 129 | `NO_PATH` | no path |
| g15 | xrd01 to xrd09, lowest latency | `NO_PATH` (the links into xrd09 have no delay) | missing delay is absent |

**srv6-labs-7-node-parallel** (two parallel pairs. xrd01-xrd05: equal metric and delay; xrd01 link 2 is the added one, link 3 the original; the added one also crosses BEL. xrd03-xrd04: IGP metric 10 on the original (xrd03 link 2, crossing UKR) and 15 on the added one (xrd03 link 3, crossing SVK and HUN), so they are not ECMP)

| ID | Request | Carrier (hand-derived) | Covers |
| --- | --- | --- | --- |
| p01 | xrd01 to xrd04, default | uN04 (the routers share the load across both links) | rules 1, 10 |
| p02 | xrd01 to xrd05, no link may touch BEL | uA (xrd01 link 3, protected) | rule 3 (parallel links), 5, 6, operator attribute |
| p03 | xrd01 to xrd05, reservation | uA (xrd01 link 2, protected) | rule 3 (parallel links, exact across ECMP), 6 |
| p04 | xrd03 to xrd04, default; the links differ in cost | uN04 (a uN never takes the costlier link) | rule 1 |
| p05 | xrd03 to xrd04, no link may cross UKR, so only the costlier link is left | uA (xrd03 link 3, protected) | rule 3 (parallel links: the costlier link), 5, 6, operator attribute |
| p06 | xrd03 to xrd04, reservation: the cheaper link is the unique shortest path, but the reservation is on one link | uA (xrd03 link 2, protected) | rule 3 (parallel links: reservation), 6 |
| p07 | xrd02 to xrd04, no link may cross UKR | uN03, then uA (xrd03 link 3, protected): `fc00:0:3:e004::` | rule 3 (parallel links), 5, operator attribute |

### Acceptance criteria (the 2d part of WP2)

| Criterion | Evidence |
| --- | --- |
| 12 to 15 TE scenarios | 15 on srv6-labs-22, plus 7 on the generated dataset; `TestScenarioFilesAgree` checks the counts |
| Cover rules 1, 2, 8, each rule 3 trigger, rule 6, a link with no delay | See the tables. The coverage subtest fails if any of them loses its request, and if a request claims parallel links on a dataset that has none |
| Paths from an independent oracle; the oracle in CI | `oracle.py`; `scenario-oracle.yml`, one job per dataset. I checked that it catches a wrong oracle: treating a missing delay as zero changes its output |
| Carriers hand-derived; a Go test checks each expands to the oracle's chosen path | `TestScenarioFilesAgree`. I checked that it catches wrong carriers: dropping a waypoint, the protected uA under compliance, a uN where exactness needs a uA, a wrong hop cost in the oracle file, a plain uN where an equal-cost parallel link breaks the constraint, the wrong parallel link, an extra SID (a uN after a final uA), and a wrong source in the carriers file each fail |
| Python only in CI, Go tests need none | `scenarios_test.go` reads the committed files |

CI on PR #9: `lint, test, build`, `e2e (preflight)`, `changes` and both `scenario oracle` jobs (srv6-labs-22 and srv6-labs-7-node-parallel) passed on the hosted runner; `api (buf, generated code)` was skipped by the path filter because nothing under `api/` changed.

### Decisions the brief did not specify

These all affect what is written in the carriers files. The three that mattered most were settled in your last two messages; I have noted how each was applied.

1. **Rule 10 applies to whole paths.** Equal-cost paths are ordered by their node-key sequence, then their link keys; the first is the chosen one. The key text is WP3's, so I compare the components it is built from and compare link IDs as numbers (link 9 before link 10).
2. **A carrier ends at the destination**: with the egress node's uN, or with a uA when the last hop is one. A node that executes the last uA decapsulates and forwards the inner packet out of that link (your answer), so no uN follows it. A service SID need not follow the uN either (your earlier correction). Brief rule 9 says both. This shortened five carriers (g10, g11, g12, p02, p03) to a single uA.
3. **A carrier is the F3216 address**: the algorithm's 32-bit block, then one 16-bit slot per SID (a uN's node field, a uA's function field), the rest zero. g10 is `fc00:3:e004::`. The first slot is a uA when its link leaves the headend (rule 5).
4. **A uN segment may cross equal-cost routes only if every one of them is acceptable.** A router that receives a packet for a uN it does not own looks up the longest matching prefix and forwards over all equal-cost paths, hashing flows across them. So a segment reproduces the path only if the path is a shortest path between its ends and every equal-cost shortest path also satisfies the request's constraints; routes of different cost are not ECMP, so a costlier one is never used. For an exact path the shortest path must also be the only one. Brief rule 2 says this. The oracle reports it as `all_shortest_valid`.
5. **Rule 3's "not on a shortest path" test uses the algorithm's own metric**, which is the IGP metric for algorithm 0 even when the request optimises delay. A request may optimise a different metric only on algorithm 0; a Flex-Algo's topology is fixed by its definition.
6. **In a delay-based Flex-Algo, a link without a delay is not in the topology.** All three Flex-Algos in srv6-labs-22 use metric type 1 (delay).
7. **An element without an operator attribute fails a filter on it** (fail closed, agreed).
8. **Rule 8 is exercised through the headend's declared uSID modes** (`Capabilities.usid_modes`). A depth overflow cannot be built here: with up to three avoided routers, no path needs more than six SIDs.
9. **Destinations are routers, not prefixes**, and the headend is the request's source router. Resolving an address to a node is WP3's and WP6's.
10. **The `cel` strings in `requests.json`** are for WP4, which will check its CEL evaluation against the structured `where` that the oracle uses. The oracle ignores them.
11. **Parallel links and reservations** (your answer, applied in brief rule 3). Links of different cost are not ECMP, so a uN uses only the cheaper one; equal-cost links share load, which is fine unless a constraint prunes one. An explicit path request with a bandwidth reservation uses a uA for every hop over parallel links, because the reservation is on one link. I applied the reservation rule to every exact request (reservation or compliance). The oracle reports `crosses_parallel_links` per segment. Your suggested second pair (xrd03-xrd04, metrics 10 and 15) gives the cases that separate these: p04 (a uN takes only the cheaper link), p05 (a constraint forces the costlier link: uA), p06 (a reservation on the cheaper link: uA although a uN would take it) and p07 (a uN, then the uA of the costlier link).

### Not covered

Rules 7 and 9 and the factored half-carrier form are not exercised.

### Open questions

- The srv6-labs-22 country assignment is invented (a country per router; your lists where the pair exists in the 7-node network). Replace it if you have a real one in mind.
