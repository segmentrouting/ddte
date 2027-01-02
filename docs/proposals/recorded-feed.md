# Proposal: The recorded feed for TE agents

Status: scope only. Roadmap item 24; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

A TE agent feed that reads a recording from a file instead of a router, through the same adapters as the live feeds, for labs, CI and research. It reads a Service Layer capture (the JSON Lines files `ddte-collector-slapi` writes) or a dataset in the generator's format. Its first inputs are the captures in `lab/datasets/srv6-labs-22/slapi/` and `lab/datasets/ddte-7-node-xrd/slapi/` (two route reflectors in one file, with link, prefix, SID and node withdrawals). It honors the capture's Start and End markers, so mark and sweep behaves as it does with a router. It replaces the replay collector's planned Service Layer mode (the replay collector keeps replaying GoBMP datasets to the platform).

## Depends on

Item 1a, which is done: its Service Layer decoder (`internal/topology/sldecode`), the agent's feed interface (`internal/teagent/feed`), the Service Layer feed in `internal/teagent/slfeed` (the recorded feed can drive the same decoder, source tracking and sink), and `internal/slapi/slapitest`, the fake server whose `Live` and `SendDump` already replay a capture's dump and live records; the captures, which exist.

## Acceptance criteria

A TE agent started with only a recorded feed holds the graph of `srv6-labs-22` and answers the scenario requests of `lab/datasets/srv6-labs-22/scenarios/README.md` with the committed expectations, with no router, bus, database or platform. A capture with a link withdrawal changes the agent's answers. Replays count the replacements the agent pushes per change, and the acceptance test says how many it expects: live on the 7-node lab a change produced exactly one, but replayed back to back 2 of 30 runs produced more (2 for a link going down, 4 for it coming back), because a burst of records can arrive in more than one batch (`docs/handoffs/service-layer-feed.md`). The test either asserts one, and fixes the batching, or asserts the bound it finds. Feeding the same capture to the agent and to the platform's Service Layer replay gives the same graph apart from fields only one carries, which `docs/notes/slapi-bgpls-mapping.md` lists.
