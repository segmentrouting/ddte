# Proposal: The recorded feed for TE agents

Status: scope only. Roadmap item 24; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

A TE agent feed that reads a recording from a file instead of a router, through the same adapters as the live feeds, for labs, CI and research. It reads a Service Layer capture (the JSON Lines files `ddte-collector-slapi` writes) or a dataset in the generator's format. Its first inputs are the captures in `lab/datasets/srv6-labs-22/slapi/` and `lab/datasets/ddte-7-node-xrd/slapi/` (two route reflectors in one file, with link, prefix, SID and node withdrawals). It honors the capture's Start and End markers, so mark and sweep behaves as it does with a router. It replaces the replay collector's planned Service Layer mode (the replay collector keeps replaying GoBMP datasets to the platform).

## Depends on

Item 1a's Service Layer decoder (package 2b) and the agent's feed interface (package 3), both built; the captures, which exist.

## Acceptance criteria

A TE agent started with only a recorded feed holds the graph of `srv6-labs-22` and answers the scenario requests of `lab/datasets/srv6-labs-22/scenarios/README.md` with the committed expectations, with no router, bus, database or platform. A capture with a link withdrawal changes the agent's answers. Feeding the same capture to the agent and to the platform's Service Layer replay gives the same graph apart from fields only one carries, which `docs/notes/slapi-bgpls-mapping.md` lists.
