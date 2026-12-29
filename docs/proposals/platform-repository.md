# Proposal: Move the platform to its own repository

Status: scope only. Roadmap item 27; target release: after the v1.0 DDTE core runs without the platform. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

Move the platform (the topology service, the central BMP feed, identity providers, the attribute registry and enrichers, telemetry and later services) to its own repository, which imports DDTE's modules; this repository keeps DDTE. The work chooses the platform's name (open in the HLD), splits the mixed packages the boundary lint rule lists, moves CI and the compose and Helm material, and keeps the integration test of DDTE with the platform running from the platform's repository. The platform's identity service imports `internal/policy`, the policy file and its decisions, which DDTE's agent and registry use too; the split must publish that package (for example under `pkg/`) or copy it.

## Depends on

Items 20, 24 and 25 (the DDTE core running without the platform); 26 (the boundary).

## Acceptance criteria

The DDTE repository builds, tests and runs its end-to-end test with no reference to the platform's code; the platform repository builds against DDTE's modules and passes the integration test with DDTE; history and issues are carried over as the maintainer decides.
