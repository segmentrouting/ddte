# Proposal: A recorded feed from a GoBMP dataset

Status: scope only. Roadmap item 30; target release: v1.1. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

A second input for the TE agent's recorded feed (item 24): a dataset in the GoBMP format, the per-topic JSON Lines files under `lab/datasets/*/gobmp/`, read from a file and put through the normalizer, so a TE agent can run on `ddte-7-node`, `srv6-labs-7-node` and `srv6-labs-7-node-parallel` (which have no Service Layer capture) with no platform, bus or database. The feed delivers a snapshot. A GoBMP dataset has no Start or End markers and no timing, so it has no marks, sweeps, live withdrawals or stepping; those are the Service Layer capture's.

The GoBMP JSON decoder (`internal/topology/gobmp`: `decode.go`, `records.go` and `normalizer.go`, about 580 lines with their golden, withdrawal and dataset tests) is platform code, and the TE agent may not import it. It has to move DDTE-side first, as the source-neutral normalizer did in package 2a of item 1a (`internal/topology/normalize`), and the platform is repointed at it. That move is the first package and most of the cost.

Quickstart option 1 stays on the platform: it is the vendor-neutral option, and a Service Layer capture is IOS XR-specific. If it ever drops the platform, it will use this item's feed.

## Depends on

Item 24, the recorded feed, whose loop and settings this input shares; the normalizer in `internal/topology/normalize` (built); `internal/dataset`, which reads the format.

## Acceptance criteria

A TE agent started with only a recorded GoBMP dataset holds the graph of `ddte-7-node` and answers its scenarios (d01 to d06) with the committed expectations, with no router, bus, database or platform. The decoder's tests pass unchanged after the move, and the platform's topology service gives the same graph from the same dataset as before. No DDTE package imports a platform package, which the lint rule checks.
