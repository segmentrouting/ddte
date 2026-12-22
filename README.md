# DDTE

Formerly DSDN.

DDTE (Decentralized Disaggregated Traffic Engineering) is an open-source SRv6 SDN control system. Endpoints and headends request SRv6 instructions over a gRPC API, and DDTE computes them against a live, multi-layer model of the network; the endpoint programs its own forwarding, or DDTE pushes the result to a headend. Each use case is an app, starting with WAN traffic engineering, built from distributed, topology-aware TE agents on a shared platform for topology and telemetry collection, identity and policy, and the bandwidth and group registries.

DDTE is the open-source implementation of the DDTE architecture in [draft-sidor-spring-ddte](https://datatracker.ietf.org/doc/draft-sidor-spring-ddte/), within the OPEN framework (Observe, Plan, and Engineer SRv6 Networks) of [draft-clad-srv6ops-open](https://datatracker.ietf.org/doc/draft-clad-srv6ops-open/). The [high-level design](docs/hld.md) explains how the two fit together.

**Status:** pre-release. The v0.1 lab milestone is built and tested in CI; the maintainer's live lab run and one design decision remain ([docs/v0.1-exit.md](docs/v0.1-exit.md)). The repository stays private until v0.1 works end to end.

## Documents

| Document | Path |
| --- | --- |
| Quickstart: run DDTE on one machine and send traffic over a path it computed | [docs/quickstart.md](docs/quickstart.md) |
| High-level design | [docs/hld.md](docs/hld.md) |
| Component designs: topology, platform services, apps, endpoint API, security, southbound, Observe and Plan, deployment | [docs/design/](docs/design/) |
| Roadmap: sub-projects beyond the current milestone | [docs/roadmap.md](docs/roadmap.md) |
| v0.1 implementation brief and exit checklist | [docs/briefs/v0.1.md](docs/briefs/v0.1.md), [docs/v0.1-exit.md](docs/v0.1-exit.md) |
| TE scenarios DDTE is tested against | [docs/te-scenarios.md](docs/te-scenarios.md) |
| API (`v1alpha1` draft) and its changelog | [api/](api/), [api/CHANGELOG.md](api/CHANGELOG.md) |
| Changelog | [CHANGELOG.md](CHANGELOG.md) |
| Decisions and open questions | [docs/decisions.md](docs/decisions.md), [docs/open-questions.md](docs/open-questions.md) |
| Contributing, security policy, code of conduct | [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md), [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) |
| Lab requirements and preflight | [lab/README.md](lab/README.md) |
| Instructions for coding agents | [AGENTS.md](AGENTS.md), [AGENTS-AUGMENT.md](AGENTS-AUGMENT.md) |

## Layout

| Path | Contents |
| --- | --- |
| `api/` | Protobuf schemas and generated Go code; a separate Go module |
| `cmd/` | One binary and container image per component: `ddte-platform`, `ddte-te-agent`, `ddte-agent-linux`, `ddte-replay`, `ddte-collector-slapi`, `ddtectl` |
| `internal/`, `pkg/` | Private and public Go packages; `pkg/` holds the graph, constraints, solvers and encoders |
| `third_party/` | Vendored third-party protos (the Cisco Service Layer API; permission in [NOTICE](NOTICE)) |
| `deploy/` | Container builds, Docker Compose and Helm charts |
| `lab/` | Datasets, the dataset generator, containerlab topologies, end-to-end tests |
| `docs/` | HLD and component designs, briefs, proposals, notes, handoffs, decisions, images |
| `.github/` | CI workflows, including the DCO sign-off check, CODEOWNERS and templates |

## Development

You need Go (the version in `go.mod`) and, for the API, `buf`. `make tools` installs the pinned `buf` and `golangci-lint` into `./bin`, which the Makefile puts first on `PATH`.

| Command | What it does |
| --- | --- |
| `make generate` | Regenerates `api/gen/go` from the protos |
| `make build` | Builds every binary in `cmd/` into `./bin` |
| `make test` | Unit tests for both Go modules, plus the license header check. No network, no external services |
| `make lint` | `golangci-lint` on both modules, and `buf lint` |
| `make test-integration` | Integration tests against Postgres and NATS (the `DDTE_TEST_*` services) |
| `make test-netns` | The Linux agent's kernel tests in a network namespace. Needs root and a kernel with SRv6 lightweight tunnels |
| `make compose-smoke`, `make helm-smoke` | Smoke tests of the Docker Compose stack and of the Helm chart on kind |
| `make e2e` | Checks that the machine can run the lab (preflight) |
| `make e2e-lab` | The containerlab traffic test on the five-router lab. Linux only, with a kernel that forwards uSID; see [lab/README.md](lab/README.md) |

Every commit carries a DCO `Signed-off-by` line; see [CONTRIBUTING.md](CONTRIBUTING.md).

## License

Apache 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
