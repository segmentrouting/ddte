# DDTE

Formerly DSDN.

DDTE is an open-source SRv6 SDN control system. Endpoints and headends request SRv6 instructions over a gRPC API, DDTE computes them against a live, multi-layer model of the network, and the endpoint programs its own forwarding. Each use case is an app, starting with WAN traffic engineering, built on a shared platform for topology collection, identity and policy, and bandwidth accounting.

**Status:** pre-release design. The repository stays private until v0.1 works end to end.

| Document | Path |
| --- | --- |
| High-level design | [docs/hld.md](docs/hld.md) |
| Component designs | [docs/design/](docs/design/) |
| v0.1 implementation brief | [docs/briefs/v0.1.md](docs/briefs/v0.1.md) |
| API (v1alpha1 draft) | [api/](api/) |
| Open questions | [docs/open-questions.md](docs/open-questions.md) |
| Decisions | [docs/decisions.md](docs/decisions.md) |
| Contributing, security policy, code of conduct | [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md), [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) |
| Lab requirements and preflight | [lab/README.md](lab/README.md) |
| Instructions for coding agents | [AGENTS.md](AGENTS.md), [AGENTS-AUGMENT.md](AGENTS-AUGMENT.md) |

## Layout

| Path | Contents |
| --- | --- |
| `api/` | Protobuf schemas and generated Go code |
| `cmd/` | One binary and container image per component |
| `internal/`, `pkg/` | Private and public Go packages |
| `deploy/` | Container builds and Helm charts |
| `lab/` | Datasets, containerlab topologies, end-to-end tests |
| `docs/` | Design documents |

## Development

You need Go (the version in `go.mod`) and, for the API, `buf`. `make tools` installs the pinned `buf` and `golangci-lint` into `./bin`, which the Makefile puts first on `PATH`.

| Command | What it does |
| --- | --- |
| `make generate` | Regenerates `api/gen/go` from the protos |
| `make build` | Builds every binary in `cmd/` into `./bin` |
| `make test` | Unit tests for both Go modules, plus the license header check. No network, no external services |
| `make lint` | `golangci-lint` on both modules, and `buf lint` |
| `make e2e` | The containerlab end-to-end tests. Needs a Linux kernel that forwards uSID; see [lab/README.md](lab/README.md) |

## License

Apache 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
