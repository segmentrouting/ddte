# Proposal: XRd lab and nightly conformance

Status: scope only. Roadmap sub-project 6; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

Serves DDTE and the platform: the nightly job runs DDTE against XRd with no platform, and the platform's BMP feed against the same routers. The 22-node srv6-labs topology as a containerlab definition with configurations, a self-hosted runner, and a nightly job that compares DDTE's computed paths with how the routers actually forward.

## Depends on

WP2 TE scenarios. The full comparison needs WP6 and the XRd nightly workflow from WP0.

## Acceptance criteria

Configurations are committed without credentials; the lab comes up from one command on the runner; the nightly runs only on schedule and manual dispatch against main, never on pull requests; for each TE scenario it confirms the routers forward along the expected path, using SRv6 Path Tracing where available and traceroute otherwise; results are published as a workflow artifact.
