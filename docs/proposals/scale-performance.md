# Proposal: Scale and performance

Status: scope only. Roadmap sub-project 11; target release: v1.0 or v1.1. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

Includes the TE agent feed scale test of `docs/archive/proposals/topology-feeds.md` (128, 256 and 512 agents streaming from XRd route reflectors). Synthetic topologies of 1,000 to 10,000 nodes from the WP2 generator, and benchmarks for SPF and constrained SPF, CEL evaluation, snapshot load, change-stream throughput and agent fan-out of path updates. Also a direct-mode scale test (v1.0 or v1.1): 128, then 256, then 512 TE agents, each streaming topology from XRd route reflectors over the Service Layer API.

## Depends on

The WP2 generator for topologies; WP4 for computation benchmarks; WP6 for fan-out.

## Acceptance criteria

Generated scale datasets are reproducible from committed parameters; benchmarks run in CI on demand with results stored as artifacts; a regression beyond an agreed threshold fails the run; a short report records where time and memory go at each size. The direct-mode test records, at each agent count, the route reflectors' CPU and memory, time from a link change on the router to every agent's graph, and the time for all agents to finish their initial snapshot after a reflector restart.
