# WP2 handoff: dataset and replay collector

WP2 is delivered as four stacked pull requests. This file has one section per pull request and is extended as each lands.

| PR | Contents | Status |
| --- | --- | --- |
| 2a | The dataset as GoBMP JSON Lines, the manifest, `internal/dataset`, the converter | merged (#6) |
| 2b | Replay collector | merged (#7) |
| 2c | Generator | merged (#8) |
| 2d | Golden table and Python oracle | this PR |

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

- The replay collector, the generator, and the golden table and oracle: 2b, 2c and 2d.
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

- The generator, and the golden table and oracle: 2c and 2d.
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

- The golden table and oracle: 2d. They run on `srv6-labs-22`, not on this dataset, as the brief says.
- Generated BGP data; asymmetric link values; Level 1 or multi-area output.

### Open questions

- Is the params schema right, in particular bit-mask affinities and `no_delay` as an explicit flag? Both follow the recorded data; please say if you would rather write affinity as named bits.
- Do you want `7-node-config/*.cfg` in the repository, for the XRd nightly? If you add them I will check them for credentials first. The generator does not need them.

## 2d: golden table and Python oracle

**Stop for your review.** Nothing in WP4 should depend on these files until you have approved the requests, `expected_carriers.json` and the decisions below.

### What was built

All in `lab/datasets/srv6-labs-22/golden/`; `golden/README.md` explains each file.

- `requests.json`: 15 requests. `operator_attributes.json`: one operator attribute (`sovereignty`, on every router).
- `oracle.py`: the independent oracle (Python and networkx; it reads the raw ArangoDB export and shares nothing with DSDN). It writes `expected_paths.json`.
- `expected_carriers.json`: the carriers, **derived by me by hand** from the oracle's paths, the SIDs in `gobmp/` and the brief's encoding rules. No script writes it. This is the file I most need you to read.
- `requirements.txt`: networkx 3.6.1 with hashes (BSD-3-Clause, no required dependencies).
- `internal/dataset/golden_test.go`: Go consistency tests, no Python needed.
- `.github/workflows/golden-oracle.yml`: re-runs the oracle and fails on any diff. It runs on pull requests touching `arango/` or `golden/`, on pushes to main touching the same, weekly, and on demand. Python 3.13, a venv, `pip install --require-hashes`, then `python -I`.

### The 15 requests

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
| g09 | xrd03 to xrd04, lowest latency, sovereignty must be eu | uN04 | operator attribute |
| g10 | xrd03 to xrd04, Flex-Algo 130, avoid xrd06 | uA (link 3, protected), uN04 | rules 3 (hop off the shortest path), 5 |
| g11 | the same path through the sovereignty attribute, compliance | uA (link 3, unprotected), uN04 | rules 3, 6, operator attribute |
| g12 | xrd03 to xrd15, Flex-Algo 128, avoid xrd07, reservation | uA (link 5, protected), uN15 | rules 3 (exact across ECMP), 6 |
| g13 | the path of g10 from a headend that declares uN only | `CAPABILITY_INSUFFICIENT` | rule 8 |
| g14 | xrd01 to xrd18, Flex-Algo 129 | `NO_PATH` (no link has affinity bit 4 on any route) | no path |
| g15 | xrd01 to xrd09, lowest latency | `NO_PATH` (the links into xrd09 have no delay) | missing delay is absent |

### Acceptance criteria (the 2d part of WP2)

| Criterion | Evidence |
| --- | --- |
| 12 to 15 golden requests | 15; `TestGoldenFilesAgree` checks the count |
| Cover rules 1, 2, 8, each rule 3 trigger, rule 6, at least one link with no delay | See the table. **Rule 3's parallel-links trigger is not covered**: this dataset has no parallel links (below). The coverage subtest fails if any other rule loses its request |
| Paths from an independent oracle; the oracle in CI | `oracle.py`; `golden-oracle.yml`. I checked that it catches a wrong oracle: treating a missing delay as zero changes the output |
| Carriers hand-derived; a Go test checks each expands to the oracle's chosen path | `TestGoldenFilesAgree`. I checked that it catches wrong carriers: dropping a waypoint, using the protected uA under compliance, using a uN where exactness needs a uA, and a wrong hop cost in the oracle file each fail |
| Python only in CI, Go tests need none | `golden_test.go` reads the committed files |

CI on PR #9: `lint, test, build`, `e2e (preflight)`, `changes` and the new `golden oracle (networkx)` job passed on the hosted runner (the oracle installed from the hash-pinned requirements and reproduced `expected_paths.json` exactly); `api (buf, generated code)` was skipped by the path filter because nothing under `api/` changed.

### Decisions the brief did not specify (please review)

1. **Rule 10 applies to whole paths.** The rule says "among equal-cost choices, lower node key, then lower link key". The oracle orders equal-cost paths by their node-key sequence, then by their link keys, and the first is the chosen one. The key text is not defined yet (WP3), so I compare the components it is built from, and compare link IDs as numbers, so link 9 sorts before link 10.
2. **Every carrier ends with the destination's uN**, including after a final uA. This follows rule 9 (service SIDs follow the egress uN). A uA for a link that leaves the headend is the first slot (rule 5).
3. **A carrier is the F3216 address**: the algorithm's 32-bit block, then one 16-bit slot per SID (a uN's node field, a uA's function field), the rest zero. For example g10 is `fc00:3:e004:4::`.
4. **Rule 2 allows equal-cost multipath inside a uN segment unless the path must be exact.** A segment reproduces the path if the path is a shortest path between its ends. If the request needs an exact path (`reservation` or `compliance`), the shortest path must also be the only one, which is rule 3's third bullet. This is why g02 is a single uN although it has two equal-cost paths.
5. **Rule 3's second bullet is judged in the algorithm's own metric.** For algorithm 0 that is the IGP metric even when the request optimises delay. A request may optimise a different metric only on algorithm 0; a Flex-Algo's topology is fixed by its definition.
6. **In a delay-based Flex-Algo, a link without a delay is not in the topology.** All three Flex-Algos in the dataset use metric type 1 (delay). This is the "missing is absent" rule applied to the algorithm itself.
7. **An element without an operator attribute is excluded by a filter on it** (fail closed). Every router has the attribute here, so no request depends on it.
8. **Rule 8 is exercised through the headend's declared uSID modes** (`Capabilities.usid_modes`). A depth overflow cannot be built here: with up to three avoided routers, no path needs more than six SIDs.
9. **Destinations are routers, not prefixes**, and the headend is the source router. The proto's resolution of an address to a node is WP3 and WP6's.
10. **The `cel` strings in `requests.json`** are for WP4, which will check its CEL evaluation against the structured `where` the oracle uses. The oracle ignores them.

### Gaps

- **Rule 3, parallel links, is not covered.** The brief says WP6's golden requests include each rule 3 bullet, but srv6-labs-22 has no two links between one pair of routers. I did not edit the recorded dataset. See the open questions.
- Rules 7 and 9 and the factored half-carrier form are not exercised.

### Open questions

- **Parallel links.** My suggestion: WP4 adds a small generated dataset with a parallel-link pair (the generator already supports it), with its own golden requests checked the same way (oracle plus hand-derived carriers). The alternative is to drop that bullet from the golden set and test it only with unit tests. Which do you prefer?
- Are decisions 1 to 8 above right? Decisions 2, 3 and 4 shape every carrier in `expected_carriers.json`.
- Is `sovereignty` (eu or us, with xrd06 and xrd17 as us) a good enough operator attribute for the golden set, or do you want a numeric link attribute too (for example carbon intensity)?
