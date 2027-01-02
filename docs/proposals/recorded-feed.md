# Proposal: The recorded feed for TE agents

Status: plan reviewed; answers recorded below. Roadmap item 24; target release: v1.0. `docs/roadmap.md` tracks it; this file is its plan.

## Scope

A TE agent feed that reads a recording from a file instead of a router, through the same decoder, source tracking and sink as the Service Layer feed, for labs, CI and research. It reads a Service Layer capture: the JSON Lines files `ddte-collector-slapi` writes. Its first inputs are the captures in `lab/datasets/srv6-labs-22/slapi/` and `lab/datasets/ddte-7-node-xrd/slapi/` (two route reflectors in one file, with link, prefix, SID and node withdrawals). It honors the capture's Start and End markers, so mark and sweep behaves as it does with a router. It replaces the replay collector's planned Service Layer mode (the replay collector keeps replaying GoBMP datasets to the platform).

A recording in the GoBMP dataset format is not part of this item (decision 5). `docs/design/topology.md` lists the recorded feed's input as "a Service Layer capture or a generator dataset"; this plan defers the second half to a later item.

## Depends on

Item 1a, which is done: its Service Layer decoder (`internal/topology/sldecode`), the agent's feed interface (`internal/teagent/feed`), the Service Layer feed in `internal/teagent/slfeed` (the recorded feed drives the same decoder, source tracking and sink), and `internal/slapi/slapitest`, the fake server whose `Live` and `SendDump` already replay a capture's dump and live records; the captures, which exist.

## What the replays showed: replacements per change

Item 1a's handoff recorded that replaying the 7-node capture back to back gave more than one replacement per change in 2 of 30 runs (2 for a link going down, 4 for it coming back). This plan repeats the measurement with the existing Service Layer end-to-end test (`internal/teagent/slfeed_e2e_test.go`), changed for the experiment and not kept: an agent with the six quickstart templates, one session holding the low-delay path from h1 to h2, both routers' live records for a window of the capture sent as fast as the fake routers can send them, and every update the session receives counted until the session was quiet.

| Window of the capture (UTC, 2026-12-30) | What it holds | Runs | Result |
| --- | --- | --- | --- |
| 04:15:41 to 04:16:20 | `r03` to `r04` down, both directions, both routers | 370, in five batches of 30 to 100 | 263 pushed one update; 107 (29%; 20% to 35% per batch) pushed two, or once three |
| 04:16:20 to 04:16:26 | `r03` to `r04` back up, both directions, both routers | 100 | 100 pushed exactly one |
| 04:16:26 to 04:18:10 | `r07`'s host prefixes down and up, then `r03`'s SID removed and re-added | 250, in two batches | 229 pushed nothing; 21 pushed a burst (20 of three withdrawals and one replacement, once twice that) |

What the runs show:

- **The two pushes are one replacement.** In every run that pushed more than once, each push carried the same path ID and the same instructions (`fc00:0:7::`). The agent made one replacement and sent it again. A trace of what the topology builder was called with in those runs shows why: a removal of the link's four entries, then an addition of two, then a removal again. The feed applied the capture's `DELETE`, `UPDATE`, `DELETE` run as separate batches instead of one, so the link went down, came back and went down again, and each change made the agent recheck the path. `Service.pushOne` forgets what it last pushed when a recheck finds the held path correct (the link had just come back), so the next removal pushed the same pending replacement again.
- **The splitting comes from batching by arrival.** The feed applies what a router has already sent as one batch (the `drain` in `Follow`) and stops at the first message of another router. Each router's messages pass through its own worker goroutine into one channel, so the two routers' messages interleave there, and a run both routers report at once is cut wherever they cross. A crude experiment, waiting 50 ms before each drain, cut the runs with two pushes from about a third to 6 in 40 and did not remove them, which fits: it waits once per router, not across routers. That is an inference, not something the experiment demonstrated; package 1 tests the design below directly.
- **The link coming back was never the problem.** It is `UPDATE` only, so there is nothing to split. The handoff's "4 for it coming back" came from a window that also held the prefix and SID events. Those are real changes, and when the window's records reach the agent in one batch they cancel out (229 of 250 runs pushed nothing). The bursts are the same splitting, on events whose intermediate states the agent legitimately acted on: with the prefix down, the path to h2 is withdrawn.
- **Live, a change gave one update.** The live check of item 1a saw one "path installed" per change, on a network whose two routers report a change within 5 ms of each other. The replay is a harsher case than the network: about 80 records from both routers arrive within microseconds, and any split shows.

## Decisions

### 1. Where the recorded feed lives

Recommended: (a), a feed in the TE agent that reads the file and drives the same decoder, tracker and sink as `slfeed`, with no gRPC. The code is in `internal/teagent/slfeed`, not a new package, so the lint rule that keeps Service Layer types at the edge needs no change, and the feed shares `slfeed`'s loop instead of copying it:

- `Follow`'s loop moves to an unexported `loop`, which owns the decoder and the sink, batches, tracks readiness and the freeze, and keeps the status. It takes its events from a producer.
- `worker` (today's code, one per router, gRPC) is the live producer. A new `player` is the recorded one: one goroutine per router, reading the capture's records in order and sending the same events (`evConnected`, `evMessage`, `evDisconnected`, `evAuthFailed`) into the same channel, so the loop has the same concurrency as it has live.
- `NewRecorded(RecordedConfig)` returns a `*Feed` whose `Name()` is `recorded` and whose `Status`, `Frozen` and `Detail` are the existing ones, so readiness, the dump and the freeze work unchanged.

What (a) does not cover, and (b) (`slfake` playing the live records after the dump, the agent on its unchanged feed) would: the gRPC client (`slapi.GRPCSubscriber`), that is the login sent as call metadata, TLS and the plaintext rules, keepalives, a refused login, the worker's backoff and reconnect, the periodic resubscribe, and the wiring from the `--sl-*` settings to all of it. Those stay covered where they are covered today: the `slfeed` tests and the end-to-end tests with `slapitest`, and the Compose `fake-routers` profile and the Helm smoke with `slfake`, which keep running and are not changed by this item. (b) would also be slower in CI (a gRPC server per router, a real clock for the pacing) and could not be stepped without a control channel into `slfake`. `slfake` is left as it is.

### 2. Pacing and batching

The feed plays in four ways. In all of them each router's first complete dump (its Start to its End) is played as fast as possible first, so the agent is ready before anything paced begins.

- **Dump only** (the default for the agent binary). The feed plays the first dump of every router in the file and holds. Nothing after it changes the graph.
- **As fast as possible** (`max`). The records after the dump play in order with no waiting.
- **The capture's own timing**, with a speed factor: `1` is real time, `10` is ten times faster. The player waits the capture's gap between runs, divided by the factor, on the feed's injected clock.
- **Stepping** is an API for tests, not a flag: `Step()` plays the next run, and `RunTo(Until)` plays up to a record index, a capture time, or a marker the test names. Both return after the agent has applied what they played (a barrier event the loop acknowledges, with no sleep). Stepping by hand in a lab is left out until a lab asks for it.

**A run** is a group of records, from any router, each less than the quiet time after the one before it in capture time. The quiet time is the live feed's setting (`--sl-settle`, below), so a recorded run and a live batch are cut by the same rule.

**The measurements behind the default.** The longest run of `DELETE`, `UPDATE`, `DELETE` records on the two captures, both routers included, counting a run as records no more than 250 ms apart (the result is the same for any gap from 100 to 250 ms):

| Capture | Live records | Runs | Longest run | Longest gap inside a run |
| --- | --- | --- | --- | --- |
| `ddte-7-node-xrd` (`r05` and `r06`) | 256 | 12 | 72 ms: node `r03` removed at 04:19:45, 114 records | 32 ms |
| `srv6-labs-22/slapi/capture.jsonl` (`xrd25`) | 22 | 6 | 44 ms: the `xrd02`-`xrd03` link going down, 8 records | 41 ms |
| `srv6-labs-22/slapi/capture-2026-12-22.jsonl` | 0 | 0 | the capture holds a dump only | |

Three times the longest run is 216 ms, and the default quiet time is 250 ms (rounded up to the next 50 ms, and over the floor of 100 ms). The runs that follow each other most closely are 290 ms apart (`xrd25`, 05:44:41) and 303 ms (`r04` to `r03` back at 04:16:24.199, `r03` to `r04` at 24.502), so 250 ms keeps them separate runs, and a quiet time of 300 ms or more would merge them. The maximum is 1 s.

**How each mode batches.** A run is one batch in every mode. The player sends a settle marker after the last record of a run, and the loop applies everything it holds, for every router, when it gets the marker, as one `Changes` call. The capture's own timestamps decide where a run ends, so the result does not depend on scheduling and is the same in all four ways of playing. Speed changes when a run arrives, not what is in it.

**The same rule live, which is the fix for the extra replacements** (decision 3). The live feed has no capture timestamps, so its marker comes from a timer: when a live data message arrives after a router's first dump, the loop holds it, and every message that arrives from any router, and applies them when none has arrived for the quiet time, and at the latest the maximum after the first. Both are settings, used by the live feed and the recorded feed alike: `--sl-settle` (default 250 ms, not under 100 ms; 0 is refused, because no wait brings the extra replacements back) and `--sl-settle-max` (default 1 s, not under the quiet time). The recorded player takes the quiet time from the same setting to cut its runs and needs no maximum, since the capture says where a run ends.

**What is never delayed.** A router's first dump is applied at its `End` with no wait, so readiness is never delayed, and so is any `Start` to `End` dump. A loss, the hold-down's expiry, the freeze and a return go through the same loop as now, on the tick, and are not held by the settle. The cost is up to 250 ms on each live change; the API's answer after a change is "within 1 to 2 seconds".

**Time.** The recorded feed runs on a virtual clock set from the records: the player sets it to a run's capture time before the loop applies the run, so the hold-down and the freeze follow the capture's own gaps. A capture that loses a router for two minutes expires its hold-down in every mode. In the timed mode the player also waits on the injected clock; the tests inject a fake one, so no test sleeps.

### 3. Replacements per change

The fix is in the batching, and the tests assert one replacement. Asserting the bound that was found (two pushes, or three) would record the bug as behavior. The live feed gets the settle of decision 2, the recorded feed gets it from the player, and the acceptance test for the 7-node capture asserts, per change, exactly one update pushed and one distinct replacement (`path_id`). Before the item merges, the test runs 300 times with `-race`, and under `GOMAXPROCS=1` and `2`, and the counts go in the pull request.

The push is made idempotent too, on its own, so that the extra update is not fixed by batching alone: `pushOne` never sends a replacement identical to the last one sent for that path while the endpoint has not adopted it (the endpoint adopts it when it renews the replacement's lease). Today the agent forgets what it last pushed when a recheck finds the held path correct, and pushes the same pending replacement again at the next change. The endpoint already holds that replacement, so a repeat tells it nothing. The test drives `Service.Changed` with a removal, an addition that makes the held path correct again, and the same removal, with no feed in it, and expects one update. A genuine flap, more than the quiet time apart, is two real changes and the agent reports each as it finds it; what the endpoint is told is its latest replacement, once. Damping a flapping link is a separate feature if a deployment asks for it.

The maintainer added a second rule, so a replacement is never out of date for long: a replacement is pending until the endpoint adopts it, and pending leases are not rechecked, so a link that goes down and comes back while the replacement is pending leaves the endpoint to adopt a path that is no longer the best. When the endpoint adopts a replacement and the graph has moved past the sequence it was computed at, the agent rechecks it at once, through the normal push (`docs/decisions.md`, 2027-01-01). The maintainer decided this on 2027-01-01 (`docs/decisions.md`).

### 4. The end of the file, and a disconnect

At the end of the file the feed holds the graph and every router stays up, as a router keeps its stream open: nothing is lost, frozen or swept, and the feed reports the end of the capture and the time it reached in its detail. Looping is not worth having in v1.0: a replay that starts over needs the capture to end where it began (the 7-node capture does; nothing makes the 22-node one), and a lab that wants one can start the agent again. If a soak test needs it later, a loop is a disconnect record followed by the dump again, which the feed already handles.

A `disconnect` record is a lost router. The player sends `evDisconnected`, or `evAuthFailed` when the record's error says `Unauthenticated` (the 7-node capture starts with four refused logins per router), and the loop does what it does for a live loss: the router's elements stay for the hold-down, the freeze starts when no router is live, and a later `connect` and `start` for that router is a return. The 7-node capture has no disconnect after its first dump, so the tests build the records (a `slapi.Record` of kind `disconnect` at a chosen time) and say so.

### 5. The GoBMP-format dataset is a separate item

Decided by the maintainer: not in v1.0, and not part of item 24. It is roadmap item 30 (v1.1, proposal `recorded-gobmp-dataset.md`), which depends on this item. What it needs and costs:

- **The decoder is the platform's.** `internal/topology/gobmp` is platform code the TE agent may not import (`AGENTS.md`; the lint rule `ddte-never-imports-the-platform`). Item 1a moved the source-neutral normalizer to `internal/topology/normalize` and left the GoBMP JSON decoder (`decode.go`, `records.go` and `normalizer.go`: about 580 lines, with their golden, withdrawal and dataset tests and testdata) behind, listed as "to be split" in `AGENTS.md`. The decoder has to move DDTE-side first, as the normalizer did in package 2a of item 1a, and the platform repointed at it: a change to the platform's ingest and its tests, and to the lint rule. That is the bulk of the cost.
- **A GoBMP dataset has no Start or End and no timing.** The recorder keeps messages per topic and the replay collector publishes them in file order. The feed would deliver a snapshot and nothing else, with none of what this item's acceptance tests use (marks, sweeps, live withdrawals, stepping).
- **What it gives.** The datasets with no Service Layer capture (`ddte-7-node`, `srv6-labs-7-node`, `srv6-labs-7-node-parallel`) could run with no platform.

`docs/design/topology.md`'s recorded-feed row says "A Service Layer capture, read from a file (v1.0); a generator dataset (v1.1)": the maintainer allowed that one sentence to change in this pull request.

### 6. Settings and guard rails

- `--recorded FILE` (environment `DDTE_TE_AGENT_RECORDED`, file key `recorded`): the capture. One file, any number of routers in it, named as the capture names them.
- `--recorded-speed VALUE` (`DDTE_TE_AGENT_RECORDED_SPEED`): `dump` (the default), `max`, or a number greater than zero.
- The hold-down is `--sl-hold-down`, which the feed shares with the Service Layer feed. `--sl-settle` and `--sl-settle-max` are new, and the live and recorded feeds share them (decision 2).
- **Not combined.** `--recorded` is refused with `--sl-router`, with `--platform` and with `--platform-attributes`. The builder runs one feed at a time from a list, and nothing chooses between feeds until item 28, so a recording next to a live feed would win or lose by list order. The agent still needs `--registry`, as every agent does.
- **Dev mode only.** `--recorded` is refused without `--dev`, as `--topology-dump` is: an agent in production that serves paths from a file is a mistake worth refusing, and dev mode is where labs and CI already run. The guard is one line in `Validate` and is cheap to relax if a lab needs mTLS with a recording.
- **Warning.** At startup the agent logs a warning that its topology comes from a recording (the file's base name, not its path), for labs and tests. The same is in the readiness detail and the dump.
- **Name.** The feed is `recorded` in readiness ("topology (feed: recorded: r05 up, r06 up; capture.jsonl held at the end)"), in logs, in `TopologyChange.Source` and in the dump's feed section, which gains a `Recording` block: the file's base name, the mode, the record index and capture time reached, and whether it has ended.
- **The file.** A capture holds no credentials. It is read once at start, and refused if it is larger than 64 MiB (the largest in the repository is 0.4 MB), if a record is malformed, or if no router in it has a complete dump. A failure that a record carries is shown in logs through `describe`, as for a live one, and no record is shown in full.

## Packages

Small, in order; each has its tests and merges on its own.

1. **Push deduplication.** `pushOne` does not send a replacement identical to the last one sent for that path while the endpoint has not adopted it. Tests, with no feed: a removal, an addition that makes the held path correct, and the same removal give one update; the replacement is sent again once the endpoint has adopted the first and a later change needs another; a withdrawal is deduplicated the same way.
2. **Settle.** `loop` extracted from `Follow` with no change in behavior, then the settle: the loop collects data messages from all routers until the queue has been quiet for `--sl-settle` (at most `--sl-settle-max`), applies each router's messages in the order received and sends one `Changes` call. Tests, on the injected clock: a `DELETE`, `UPDATE`, `DELETE` run across two routers, interleaved, is one call with its net change; the maximum; a first dump is applied at its `End` with no wait; a loss, the hold-down's expiry and the freeze are not held; the limits on the settings; `TestATEAgentOnTheServiceLayerFeedAnswersWithNoPlatformBusOrDatabase` asserts exactly one update and one distinct replacement for the 7-node link down and up, repeated as decision 3 says.
3. **The player.** `NewRecorded`, the `player`, the four ways of playing, the virtual clock, the run marker, `Step` and `RunTo`, the end of the file, `disconnect` handling, the `Recording` status. Tests: the 7-node capture's two dumps give a ready feed with 7 nodes and 40 links (the live check of item 1a counted 185 elements in all, which the test checks too if the decoder gives the same); each router's dump alone is enough; a run is one batch in every mode; timed mode at several factors on a fake clock; `disconnect` and `Unauthenticated` records, the hold-down and the freeze, with records built in the test; malformed, oversized and incomplete files refused.
4. **Settings.** The flags, the `Validate` rules, the warning, readiness and the dump. Tests: each refusal, each default, the environment and file keys, the warning's text with no path, the dump's `Recording` block.
5. **The 22-node acceptance** (criteria 1, 2 and 4).
6. **The 7-node acceptance** (criteria 3 and 5).
7. **Compose profile** (may be its own pull request): a profile next to the Service Layer one that mounts a capture and starts the agent with `--recorded`, and a smoke that requests the six carriers. It needs no `fake-routers`, and it is the no-platform stack item 25 builds on.

## Tests and CI

- Packages 1 to 6 are unit tests, run by `make test` in the `lint, test, build` job. They use in-process servers and the in-process registry stand-in the existing agent tests use: no network, Postgres, NATS or platform. That job takes 53 s now, and the agent, feed and decoder tests together take about 2.5 s on a laptop; the plan expects the new tests to add about 5 s, and package 6 reports the measured figure.
- No new integration test, and no change to the `integration (postgres)` job (91 s).
- Package 7 adds one service start and six requests to the `compose (smoke)` job, which takes 235 s now; the plan expects about a minute and package 7 reports the measured figure. The Helm smoke (328 s) is unchanged: the chart has no recorded option.
- The repetition in decision 3 is run locally and reported in the pull request; CI runs the test once, as it does every other.

## Acceptance criteria

1. **The 22-node lab, recorded feed only.** A TE agent started with only a recorded feed (`srv6-labs-22/slapi/capture-2026-12-22.jsonl`, taken within two hours of the GoBMP export the scenarios come from) holds the graph and answers the scenario requests of `lab/datasets/srv6-labs-22/scenarios/README.md` with the committed expectations in `expected_carriers.json`, through a session and through the unary call, with no router, bus, database or platform. That is 13 of the 15: `g09` and `g11` name an operator attribute (`country_codes`), which an agent with no platform cannot read (operator attributes need the platform; see items 21 and 28), and the test asserts they are refused for that reason. The maintainer accepted 13 of 15 for this item. If a scenario other than those two differs, the item stops there and reports it: the decoder's parity with GoBMP covers the graph's elements, and this is the first check of the answers.
2. **The 22-node link withdrawal.** On the other capture (`capture.jsonl`, with the `xrd02`-`xrd03` flap, 12 seconds between its directions), stepping to each event changes a held path as the timeline says, and the test counts the replacements.
3. **The 7-node lab, stepped.** `ddte-7-node-xrd/slapi/capture.jsonl` gives the quickstart's six carriers: plain `fc00:0:7::`, low-delay `fc00:0:3:7::`, flex-128 `fc00:1:7::`, avoid-r05 `fc00:0:2:7::`, flex-129 `fc00:2:7::`, avoid-r06 `fc00:0:4:7::`. Stepping to the `r03` to `r04` down (04:15:41) moves low-delay to `fc00:0:7::` with exactly one update and one distinct replacement; the other direction (04:16:06) pushes nothing; stepping to the link back (04:16:23 to 24) moves it back with exactly one. The prefix, SID and node events each change the answers as the timeline says, and each step's expected answer is written down before the test is run:

   | Step (capture time) | What the agent does | Basis |
   | --- | --- | --- |
   | `r07`'s host prefixes down (04:16:53), back (04:17:15) | The path to h2 is withdrawn, then recreated | Measured in the replays above, as three withdrawals and a replacement when the events split |
   | `r03`'s SID and prefix `fc00:2:3::` removed (04:17:55), back (04:18:09) | To be worked out from the topology in package 6 | Not measured |
   | Node `r03` removed (04:19:45), back (04:20:55) | To be worked out from the topology in package 6 | Not measured |

   Where a result is not what the topology says it should be, the item stops and reports it.
4. **The graph agrees with the platform's decoder** (accepted by the maintainer as a unit test). For the 22-node same-hour pair, the agent's graph from the recorded feed and the GoBMP export read by the platform's decoder agree on keys and on the fields path computation reads (`internal/topology/parity`, as `topocompare` does), apart from the 13 elements only GoBMP has (5 BGP speakers and 8 peering links; `docs/notes/slapi-bgpls-mapping.md`, section 4). It is a unit test: tests in DDTE packages may import the platform's decoder, as the decoder's own parity test does. Two parts of the original criterion cannot be met as it was written: the platform reads no Service Layer stream today, so "feeding the capture to the platform through `ddte-collector-slapi`" has no receiver, and the 7-node XRd lab has no GoBMP recording in the repository, so its parity stays the live check of item 1a. Parity for the 7-node lab in CI needs a GoBMP recording and a Service Layer capture taken in the same session, which is a later capture task (item 1b or item 6).
5. **One replacement per change**, as decision 3 says.

## Decided by the maintainer (2027-01-01)

1. The settle time, with its quiet time and maximum measured on both captures and set by flags (decision 2), and the push deduplication (decision 3).
2. Parity by unit test against the GoBMP decoder on the 22-node same-hour pair; the 7-node parity stays the live check until a same-session capture exists.
3. 13 of the 15 scenarios, with `g09` and `g11` asserted as refused.
4. The GoBMP dataset is item 30 (v1.1).
5. Not raised in the review, so the plan stands as written: `--recorded` needs dev mode, and is refused with `--sl-router` and `--platform`.
6. Quickstart option 1 stays on the platform, which is the vendor-neutral option, and a Service Layer capture is IOS XR-specific. If it ever drops the platform, it will use item 30's feed.
7. A flap longer than the quiet time is two real changes; damping is a separate feature if a deployment asks for it.
