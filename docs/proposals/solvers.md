# Proposal: Solvers

Status: not started. Roadmap sub-project 8; target release: Not scheduled. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

Further path computations behind the computation library's solver interface: disjoint pairs (Suurballe or Bhandari) with node, link and SRLG disjointness, k-shortest paths, and min-max utilization. Later, an out-of-process global optimizer behind the same interface.

## Depends on

WP4 interfaces.

## Acceptance criteria

Each solver has TE scenarios in the brief's style, with expectations from an independent oracle; disjointness is verified, not assumed; results are deterministic under the brief's tie-break rule; benchmarks on generated topologies are recorded; the encoder turns every solver result into carriers under the SRv6 encoding rules without solver-specific code.
