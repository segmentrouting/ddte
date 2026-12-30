# AGENTS.md

Instructions for AI coding agents, and for the humans who work alongside them, in the DDTE repository. Also follow `AGENTS-AUGMENT.md` for execution, delegation and verification rules. A subdirectory may have its own `AGENTS.md` with rules for that directory; it adds to this file and never overrides it.

## What DDTE is

DDTE is an open-source SDN control system. Endpoints (headends, hosts, pods, CPEs, gateways, applications) request SRv6 instructions over a gRPC API; DDTE computes them against a live, multi-layer model of the network, and the endpoint programs its own forwarding. Operators or TE agents can also push policies to headends. DDTE is itself an **app**: the SRv6 traffic engineering of the DDTE draft, built from TE agents and `ddte-registry` (bandwidth registry, group registry, intent templates and the color map, basic policy). It runs on its own. The **platform** is optional: it extends DDTE (operator attributes, identity providers, measured link utilization, central BGP tables) and hosts other apps such as MRC (central topology collection, the attribute registry and enrichers, tenants and security groups, allocation, telemetry, analytics). See "DDTE and the platform" in `docs/hld.md`.

## Sources of truth

When sources disagree, the earlier one wins. Never resolve a disagreement silently: raise it.

1. The protobuf definitions in `api/proto/`.
2. The design: the overview, `docs/hld.md`; then the DDTE and platform HLDs, `docs/ddte-hld.md` and `docs/platform-hld.md`; then the component designs in `docs/design/`.
3. The plan: `docs/roadmap.md` and the proposal for the item you are working on, in `docs/proposals/`. There are no milestone briefs; the v0.1 brief is archived in `docs/archive/briefs/`.
4. Settled implementation decisions: `docs/decisions.md`.
5. This file and `AGENTS-AUGMENT.md`.
6. Existing code and comments.

If something you need is not specified in any of them, stop and ask, or record it in `docs/open-questions.md` in your PR. Do not invent product behavior.

Where questions and decisions go:

- **Design questions** (the answer would change the design) are listed in the Open questions section of the design document they belong to: a component design in `docs/design/`, or the project HLD for questions that cross components. When one is decided, that document's text changes to say the answer and the item is removed. Do not log design decisions anywhere else.
- **Implementation questions** go in `docs/open-questions.md`, one row each. If one depends on a design question, link to the design item instead of repeating it.
- **Planned work**: `docs/roadmap.md` lists every item, one row each, linked to its proposal in `docs/proposals/`; its "Working on an item" section is the process. Do not record future work in handoffs or exit checklists. When an item is done, its proposal moves to `docs/archive/proposals/` and its row to the archive's list of completed items.
- **Settled implementation decisions** move from `docs/open-questions.md` to `docs/decisions.md`, under their area, once the maintainer decides. `docs/open-questions.md` holds only questions that are still open.

## Repository layout

| Path | Contents |
| --- | --- |
| `api/` | Protobuf schemas, buf configuration and generated Go code; a separate Go module (`github.com/segmentrouting/ddte/api`) |
| `cmd/<binary>/` | One directory, binary and container image per component: `ddte-te-agent`, `ddte-agent-linux`, `ddtectl`, `ddte-collector-slapi` (DDTE); `ddte-platform`, `ddte-replay` (the platform); `ddte-registry` is being built (roadmap 20) |
| `internal/` | Private implementation, one package tree per component |
| `pkg/` | Public Go packages other projects may import: graph, constraints, solvers, encoders |
| `third_party/` | Vendored third-party protos, unmodified, with generated Go code. Today only `cisco-service-layer/` (permission in `NOTICE`); see its README for who may import it |
| `deploy/` | Container builds and Helm charts |
| `lab/` | Datasets, the dataset generator, containerlab topologies, end-to-end tests |
| `docs/` | Project HLD, component designs (`design/`), briefs, design proposals (`proposals/`), handoffs (`handoffs/`, with those of finished milestones in `archive/`), decisions, open questions, notes (findings about external systems), images |

The main Go module is `github.com/segmentrouting/ddte`. It consumes the `api` module through a `replace` directive pointing at `./api`.

## Non-negotiables

**Licensing**
- Every source file starts with `// SPDX-License-Identifier: Apache-2.0` and the project copyright line.
- Allowed dependency licenses: Apache-2.0, MIT, BSD-2/3-Clause, ISC, MPL-2.0. Ask before adding anything else (GPL, LGPL, AGPL, or unusual licenses).
- Never add source-available or non-OSI dependencies (BSL/BUSL, SSPL, Elastic License, Commons Clause). This excludes, among others, ArangoDB 3.12+, Redpanda and Memgraph.
- Do not copy vendor material into the repository. The one exception is the Cisco Service Layer protobuf files, which are used with permission recorded in `NOTICE`, vendored unmodified in `third_party/cisco-service-layer/`.

**Confidential material**
- Never paste, quote or summarize documents marked confidential, internal or under NDA into code, comments, commits, issues or prompts. If you are given one, stop and say so.
- Design from the HLD, the component designs and the briefs only.

**Security**
- No secrets, credentials, private keys or customer data in the repository, test data included.
- mTLS between components by default. Dev mode (static token) binds to loopback unless explicitly overridden, and logs a warning at startup.
- Never log credentials, tokens or full certificates.
- The Endpoint API returns instructions only to tier-2 and tier-3 endpoints (no graph names, vertex or edge IDs, utilization data). Tier-1 endpoints may also receive topology detail for their own paths (segment types, node and adjacency identifiers, marks on EPE peer SIDs and other domains' binding SIDs). The only other exception is debug mode, which the server must explicitly enable.
- Tenant comes from the caller's identity, never from request fields.
- Validate every input at the API boundary. Treat enricher and MCP-sourced data as untrusted.

**Architecture**
- API changes start in `api/` and land, reviewed, before the code that uses them changes.
- Code shared between components lives in `pkg/` (public) or a shared `internal/` package, never copied between components.
- The graph database is never on the request path. Apps compute against in-memory graphs built from a snapshot plus versioned changes.
- Agents are stateless: everything they hold is rebuilt from the topology feed and client replay.
- **DDTE never depends on the platform.** No TE agent, `ddte-registry` or endpoint agent needs a platform service to start, compute, reserve or program, and DDTE packages never import platform packages. Topology flows from the network to the TE agents; the platform is never a step between them. Both live in this repository for now, behind a boundary that a lint rule enforces (roadmap item 26). The directories:
  - **DDTE**: `cmd/ddte-te-agent/`, `cmd/ddte-agent-linux/`, `cmd/ddtectl/`, `cmd/ddte-collector-slapi/` (a capture tool), `cmd/ddte-registry/` (being built), `cmd/ddte-programmer-iosxr/` and `cmd/ddte-agent-cilium/`; `internal/teagent/`, `internal/agentlinux/`, `internal/ctl/`, `internal/slapi/`, `internal/topology/sources/`, `internal/topology/normalize/`, `internal/topology/sldecode/`, `internal/registry/`, `internal/policy/` (the basic policy file and its decisions) and `internal/mtls/`; and `pkg/`.
  - **Platform**: `cmd/ddte-platform/`, `cmd/ddte-replay/`; `internal/platform/`, `internal/replay/`, `internal/operator/`, `internal/identity/`, `internal/topology/gobmp/`, `internal/topology/ingest/`, `internal/topology/service/`, `internal/topology/store/`.
  - **Shared by both**: `api/`, `third_party/`, `internal/config/`, `internal/devauth/`, `internal/natsconn/`, `internal/runner/`, `internal/dataset/` and the types in `internal/topology/`.
  - **Mixed, to be split**: `internal/operator/` (the attribute registry is the platform's, intent templates belong to `ddte-registry`), `internal/identity/` (the platform's identity service, which imports `internal/policy`; the basic policy itself is DDTE's, in `internal/policy/` and `internal/registry/policy/`) and the topology adapters (the TE agent embeds them, so they move out of the platform's tree).
  - **API packages** (`api/proto/ddte/`): DDTE are `ddte.common`, `ddte.endpoint`, `ddte.registry` and `ddte.agentinternal`; platform are `ddte.operator` and `ddte.identity`; mixed is `ddte.topology` (the normalized model types are DDTE's, `TopologyService` is the platform's; it splits when the platform moves to its own repository). The lists are in `api/packages.yaml`, the one place they are written, and `make lint` runs `lab/tools/protodeps`, which reads it. A platform package may import a DDTE package, never the reverse: a DDTE proto package never imports a platform or a mixed one. Put a type that both sides use in `ddte.common`.
- Solvers, constraint evaluation and encoders are in-process Go interfaces. Collectors, enrichers, southbound programmers, identity-provider adapters and global optimizers are out-of-process gRPC plugins.
- DDTE follows natural routing first: explicit paths only when a constraint requires them. MRC never pins flows to paths.
- Encoders respect the endpoint's declared maximum SID depth and return `CAPABILITY_INSUFFICIENT` rather than truncate.
- Service Layer types stay at the edge. Only a collector, an adapter or a southbound programmer that talks to IOS XR may import `third_party/cisco-service-layer/`. They never appear in `api/`, `pkg/` or the normalized topology model; adapters convert them at the boundary. The lint rule `service-layer-types-stay-at-the-edge` lists the packages that may: `internal/topology/sldecode/`, `internal/slapi/`, `cmd/ddte-collector-slapi/` and the agent's Service Layer feed, `internal/teagent/slfeed/`.
- Reuse ideas from Jalapeno and syd where the HLD says to, not their code structure.

## Tech stack

| Area | Choice |
| --- | --- |
| Language | Go (version pinned in `go.mod`; use the current stable release) |
| APIs | gRPC, protobuf managed with `buf`; REST via grpc-gateway |
| Bus | NATS JetStream (`nats.go`) |
| Store | Postgres (`pgx`); the Apache AGE graph is written from v1.1 |
| Constraints | CEL (`cel-go`) |
| Telemetry | OpenTelemetry (metrics, traces, logs); `log/slog` for structured logs |
| Host programming | `vishvananda/netlink` (seg6, seg6local); `cilium/ebpf` |
| Lab | Docker, containerlab |

Ask before adding a new major dependency, even one with an allowed license.

## Code conventions

- `gofmt`, `goimports` and `golangci-lint` clean. Run `make lint` before every commit.
- Pass `context.Context` through every call that does I/O. No goroutine without a way to stop it.
- Wrap errors with `%w` and context. Return typed gRPC status codes with details at API boundaries (`OUT_OF_POLICY`, `CAPABILITY_INSUFFICIENT`, `NO_PATH`, `RESERVATION_FAILED`, `PREEMPTED`, `DRAINING`).
- No package-level mutable state. Configuration comes from flags, environment and a config file, in that order of precedence.
- Exported identifiers have doc comments. Comments explain why, not what.
- Keep functions small and names plain; prefer the standard library.

## Build and test

| Command | What it does |
| --- | --- |
| `make generate` | Runs `buf generate` in `api/` |
| `make build` | Builds every binary in `cmd/` |
| `make tools` | Installs the pinned `buf` and `golangci-lint` into `./bin` |
| `make test` | Unit tests, no network, no external services |
| `make test-integration` | Tests tagged `integration`, which need the `DDTE_TEST_*` services (Postgres, NATS) |
| `make test-netns` | The Linux agent's kernel tests, in a network namespace; needs root and a seg6 kernel |
| `make lint` | `golangci-lint`, `buf lint` |
| `make vendor-check` | Checks the vendored Service Layer protos against the pinned upstream commit; needs the network |
| `make e2e` | The lab preflight: the machine can run the lab, the kernel forwards uSID and the tools are installed |
| `make e2e-lab` | Deploys the five-router lab with containerlab and runs the traffic test (Linux only) |
| `make compose-smoke` | Builds the images and smoke-tests the Docker Compose stack |
| `make helm-smoke` | Installs the Helm chart in a throwaway kind cluster and requests two paths |

- Tests are deterministic: no wall-clock sleeps, no unseeded randomness. Use table-driven tests. New behavior ships with tests; bug fixes ship with a test that fails without the fix.
- Topology-dependent tests use the BGP-LS dataset in `lab/datasets/`, published by the replay collector. Never require a live router or XRd image in unit or CI tests.
- API changes pass `buf lint` and `buf breaking`. Breaking changes are allowed only in `v1alpha*` packages and are noted in `api/CHANGELOG.md`.
- CI runs only the jobs a change's paths require; the minimal end-to-end checks (`make e2e`, then `make e2e-lab`) run on pull requests that touch `cmd/`, `internal/`, `pkg/`, `api/`, `lab/`, the `Makefile`, `go.mod` or the workflow.

## Commits and pull requests

- One logical change per pull request; keep them small enough to review in one sitting.
- Commit messages: imperative subject under 72 characters, then a body explaining why.
- Contributions use the Developer Certificate of Origin: every commit carries a `Signed-off-by` line from its author. An agent never adds a sign-off on its own. Before it commits, it shows the human who will be the author what changed and how it was tested, and asks whether to sign off; it adds the line (`git commit -s`) only if that person says yes, for that pull request, in the conversation. If the person says no, or the agent adds commits later, it asks again. The pull request description says the sign-off was added at the author's request.
- Changes beyond small fixes reference a design proposal in `docs/proposals/`.
- The PR description lists what changed, how it was tested, and any open questions.

## Stop and ask when

- A requirement is ambiguous, or the HLD, brief and protos disagree.
- A change would alter an API, a security property, a license or a dependency.
- You would need confidential material, credentials or real network data to proceed.
- A test needs a live router or a non-public image.
