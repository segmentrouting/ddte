# Proposal: Solvers

Status: scope only. Roadmap sub-project 8; target release: v1.0 (min-max utilization later). `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

Further path computations behind the computation library's solver interface. In v1.0: constrained shortest path first with bandwidth (links without enough available bandwidth are excluded), disjoint pairs (Suurballe or Bhandari) with link, node and SRLG disjointness that report the diversity actually achieved, and k-shortest paths. Later: min-max utilization, and an out-of-process global optimizer behind the same interface.

## Depends on

WP4 interfaces.

## Acceptance criteria

Each solver has TE scenarios in the brief's style, with expectations from an independent oracle; disjointness is verified, not assumed; results are deterministic under the brief's tie-break rule; benchmarks on generated topologies are recorded; the encoder turns every solver result into carriers under the SRv6 encoding rules without solver-specific code.
