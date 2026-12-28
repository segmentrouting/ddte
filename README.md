# DDTE

This repository currently holds two projects that work together:

1. **DDTE** (Decentralized Disaggregated Traffic Engineering), an open-source SRv6 traffic-engineering app, and the current primary focus of this repository.

2. **The platform**, a use-case-agnostic SDN platform that DDTE and future apps plug into. Each use case can be thought of as an app, and WAN traffic engineering is the first. Eventually this infrastructure platform will move into its own repository.

- **DDTE** runs on its own. Distributed, topology-aware TE agents learn topology straight from the network and compute paths close to the headends they serve, and one central service, `ddte-registry`, holds the bandwidth and group registries and the intent templates.

- **The platform** extends DDTE and hosts other SDN apps: central topology collection (BGP and BGP-LS through BMP), operator-defined attributes, identity and policy, telemetry and analytics. DDTE never depends on it. With it, DDTE gains, for example, constraints on operator attributes and the central BGP tables for egress and internet TE.

DDTE is the open-source implementation of the DDTE architecture in [draft-sidor-spring-ddte](https://datatracker.ietf.org/doc/draft-sidor-spring-ddte/), within the OPEN framework (Observe, Plan, and Engineer SRv6 Networks) of [draft-clad-srv6ops-open](https://datatracker.ietf.org/doc/draft-clad-srv6ops-open/): DDTE is the core of Engineer, and the platform carries Observe and Plan. The [high-level design](docs/hld.md) explains how DDTE, the platform and OPEN fit together.

**Status (December 28, 2026):** pre-release, building v1.0 components.

## Documents

| Document | Path |
| --- | --- |
| **Quickstart**: run DDTE on one machine and send traffic over a path it computed | [docs/quickstart.md](docs/quickstart.md) |
| **High-level design** | [docs/hld.md](docs/hld.md) |
| **Component designs**: topology, platform services, apps, endpoint API, security, southbound, Observe and Plan, deployment | [docs/design/](docs/design/) |
| **TE scenarios** DDTE is tested against | [docs/te-scenarios.md](docs/te-scenarios.md) |
| **API** (`v1alpha1` draft) and its changelog | [api/](api/), [api/CHANGELOG.md](api/CHANGELOG.md) |
| **Roadmap**: all planned work, each item linked to its proposal in `docs/proposals/` | [docs/roadmap.md](docs/roadmap.md) |
| **Decisions and open questions** | [docs/decisions.md](docs/decisions.md), [docs/open-questions.md](docs/open-questions.md) |
| **Lab requirements** and preflight | [lab/README.md](lab/README.md) |
| v0.1 implementation brief and live lab result | [docs/briefs/v0.1.md](docs/briefs/v0.1.md), [docs/handoffs/v0.1.md](docs/handoffs/v0.1.md) |
| Archive of finished milestones (work package handoffs) | [docs/archive/](docs/archive/README.md) |
| Changelog | [CHANGELOG.md](CHANGELOG.md) |
| Contributing, security policy, code of conduct | [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md), [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) |
| Instructions for coding agents | [AGENTS.md](AGENTS.md), [AGENTS-AUGMENT.md](AGENTS-AUGMENT.md) |

## Layout

| Path | Contents |
| --- | --- |
| `api/` | Protobuf schemas and generated Go code; a separate Go module |
| `cmd/` | One binary and container image per component: `ddte-te-agent`, `ddte-registry` (being built), `ddte-agent-linux`, `ddtectl`, `ddte-collector-slapi` (DDTE); `ddte-platform`, `ddte-replay` (the platform) |
| `internal/` | Private implementation, one package tree per component |
| `pkg/` | Public Go packages other projects may import, the path computation library: `graph` (the in-memory multi-topology graph, built from a topology snapshot plus the changes after it), `constraints` (evaluates CEL intent templates over attributes), `solvers` (shortest path, and shortest path through required routers), `encoders` (turns a path into SRv6 uSID carriers that fit the endpoint's SID depth) and `compute`, which ties them together: an intent template and two endpoints in, an encoded path or a typed error out. The TE agent calls it for every request |
| `third_party/` | Vendored third-party protos (the Cisco Service Layer API, others) |
| `deploy/` | Container builds, Docker Compose and Helm charts |
| `lab/` | Datasets, the dataset generator, containerlab topologies, end-to-end tests |
| `docs/` | HLD and component designs, briefs, proposals, notes, handoffs, the archive of finished milestones, decisions, images |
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
