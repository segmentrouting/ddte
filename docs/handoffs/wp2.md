# WP2 handoff: dataset and replay collector

WP2 is delivered as four stacked pull requests. This file has one section per pull request and is extended as each lands.

| PR | Contents | Status |
| --- | --- | --- |
| 2a | The dataset as GoBMP JSON Lines, the manifest, `internal/dataset`, the converter | this PR |
| 2b | Replay collector | not started |
| 2c | Generator | not started |
| 2d | Golden table and Python oracle | not started |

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
