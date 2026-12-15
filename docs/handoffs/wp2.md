# WP2 handoff: dataset and replay collector

WP2 is delivered as four stacked pull requests. This file has one section per pull request and is extended as each lands.

| PR | Contents | Status |
| --- | --- | --- |
| 2a | The dataset as GoBMP JSON Lines, the manifest, `internal/dataset`, the converter | merged (#6) |
| 2b | Replay collector | this PR |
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
