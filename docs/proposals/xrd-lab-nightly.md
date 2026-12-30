# Proposal: XRd lab and nightly conformance

Status: in progress; the lab is built in srv6-labs, and the runner and the nightly job are not started. Roadmap item 6; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

Serves DDTE and the platform: the nightly job runs DDTE against XRd with no platform, and the platform's BMP feed against the same routers. The lab is the srv6-labs DDTE 7-node XRd lab ([`2-use-case-topologies/ddte`](https://github.com/segmentrouting/srv6-labs/tree/main/2-use-case-topologies/ddte)): seven routers, two Linux hosts, Flex-Algo 128 and 129, link delays, BMP to GoBMP, and the Service Layer API on the route reflectors. It is the network of the quickstart and of the `ddte-7-node` dataset, and its containerlab definition and configurations live in srv6-labs, not in this repository. The rest is a self-hosted runner and a nightly job that deploys the lab at a pinned srv6-labs commit and compares DDTE's computed paths with how the routers actually forward.

## Depends on

WP2 TE scenarios, and the `ddte-7-node` scenarios (d01 to d06). The full comparison needs WP6 and the XRd nightly workflow from WP0; the comparison with no platform needs item 1a's Service Layer feed.

## Acceptance criteria

The lab is deployed from a pinned srv6-labs commit, and router logins reach the runner as secrets, never committed; the lab comes up from one command on the runner; the nightly runs only on schedule and manual dispatch against main, never on pull requests; for each TE scenario it confirms the routers forward along the expected path, using SRv6 Path Tracing where available and traceroute otherwise; results are published as a workflow artifact.
