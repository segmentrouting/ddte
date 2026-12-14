# DSDN

DSDN is an open-source SRv6 SDN control system. Endpoints and headends request SRv6 instructions over a gRPC API, DSDN computes them against a live, multi-layer model of the network, and the endpoint programs its own forwarding. Each use case is an app, starting with WAN traffic engineering, built on a shared platform for topology collection, identity and policy, and bandwidth accounting.

**Status:** pre-release design. The repository stays private until v0.1 works end to end.

| Document | Path |
| --- | --- |
| High-level design | [docs/hld.md](docs/hld.md) |
| v0.1 implementation brief | [docs/briefs/v0.1.md](docs/briefs/v0.1.md) |
| API (v1alpha1 draft) | [api/](api/) |
| Open questions | [docs/open-questions.md](docs/open-questions.md) |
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

## License

Apache 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
