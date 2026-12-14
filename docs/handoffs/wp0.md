# WP0 handoff: monorepo skeleton

Branch `wp0-skeleton`, stacked on `api-config-headers` (see "Decisions").

## What was built

- **Go modules.** Root `go.mod` (`github.com/segmentrouting/dsdn`, `go 1.27.5`) with `replace github.com/segmentrouting/dsdn/api => ./api`. `api/go.mod` already pins the same version.
- **Trees.** `cmd/` with a stub `main` for each of `dsdn-platform`, `dsdn-replay`, `dsdn-wan-te`, `dsdn-agent-linux` and `dsdnctl`; `internal/{topology,identity,operator,wante}` and `pkg/{graph,constraints,solvers,encoders}` as `doc.go` packages naming the work package that implements them; `deploy/` with a README; `lab/` with `README.md` and `preflight.sh`.
- **Makefile.** The existing `generate` is unchanged. Added `tools`, `build`, `test`, `lint`, `e2e`. `make tools` installs buf v1.76.0 and golangci-lint v2.16.0 into `./bin`, which comes first on `PATH`.
- **`.golangci.yml`.** golangci-lint v2: the standard linters plus `errorlint`, `misspell`, `noctx` and `revive`; `gofmt` and `goimports`. `api/gen/` is excluded, from the root and from `api/`.
- **License headers.** `internal/repocheck` is a test, run by `make test`, that fails for any `.go`, `.proto`, `.sh`, `.yml`, `.yaml` or `Makefile` without the SPDX and copyright lines in its first three lines.
- **Workflows.** `ci.yml` (lint, test, build; api checks), `e2e.yml` (the preflight on `ubuntu-24.04`), `xrd-nightly.yml` (disabled).
- **Preflight.** `lab/preflight.sh`, brought forward from WP8.
- **Docs.** README development section, root `CHANGELOG.md`, `lab/README.md`.

## Acceptance criteria

The brief's WP0 criterion is that everything passes in CI. It does: on PR #3, `changes`, `lint, test, build`, `api (buf, generated code)` and `e2e (preflight)` all passed (runs 49364703448 and 49364703425). The Locally column records what was checked before pushing.

| Criterion | Locally | CI |
| --- | --- | --- |
| `go.mod` with `replace` to `./api` | `go build ./...` passes | pass (`lint, test, build`) |
| Makefile: `generate`, `build`, `test`, `lint`, `e2e` | `generate` is deterministic (clean tree after rerun); `build` makes five binaries; `test` and `lint` pass on both modules; `e2e` runs the preflight and exits 2 on macOS as designed | pass |
| `.golangci.yml` | Exclusion proven: a formatting violation planted in `api/gen` is ignored, and one in `pkg/` is caught | pass |
| CI workflow with path filters | The `changes` logic was run by hand on sample file lists; YAML parses | pass |
| `cmd/`, `internal/`, `pkg/`, `deploy/`, `lab/` trees | Present | n/a |
| Three workflow files | Written; YAML parses | pass |
| `lab/preflight.sh` | Failure path verified on a real Linux kernel (below). | pass: End (uN) and End.X (uA) installed on the hosted runner |
| Go pinned in both `go.mod` files | `go 1.27.5` in both | n/a |
| `api/gen/` excluded from golangci-lint | Verified as above | pass |

### Preflight, what was and wasn't seen

**On the hosted runner it passes:** kernel `7.0.0-1020-azure`, iproute2 6.1.0, both routes installed. So iproute2 6.1.0 is new enough for `flavors next-csid`, and the privilege assumptions hold on `ubuntu-24.04`. This checks route installation only, not the lab itself.

Locally, I ran it in a privileged `ubuntu:24.04` container on Docker Desktop (linuxkit kernel 7.0.14, iproute2 6.1.0). It failed with `lwt encapsulation type not supported`, because that kernel has `CONFIG_IPV6_SEG6_LWTUNNEL` unset (`/proc/config.gz`). That confirms the failure message and the exit status. Both are written up in `lab/README.md`: **Docker Desktop cannot run the lab.** The pass path was first seen on the hosted runner, not locally.

## Decisions the brief did not specify

- **Stub `main` packages are empty.** `func main() {}` with a doc comment, so `make build` has something to build and no behavior is invented. The dev-mode flag and the flags, environment, config-file precedence arrive with each binary's work package.
- **Header check is a Go test**, not a script, so it runs in `make test` everywhere and needs no new top-level directory. It skips `.git`, `bin` and `datasets`. It found two files already missing headers (`api/buf.yaml`, `api/buf.gen.yaml`).
- **Stacked PR.** Fixing those two files touches `api/`, and `api/` changes are their own PR, so they are on `api-config-headers` and this branch is stacked on it. Merge that one first.
- **Path filtering is a `git diff` in a `changes` job**, with no third-party action. The `go` job runs for anything that is not documentation, because the header check covers scripts and workflows. The `api` job runs for `api/`, the Makefile and `ci.yml`.
- **Tools come from `make tools`**, pinned in the Makefile, not from marketplace actions. Only `actions/checkout@v4` and `actions/setup-go@v5` are used.
- **XRd nightly is gated** on the repository variable `XRD_RUNNER_ENABLED == 'true'`, the ref being `refs/heads/main`, and the runner label `dsdn-xrd`. It has no `pull_request` trigger.
- **`buf breaking` reports and warns**, it does not fail the job, because `v1alpha1` allows breaks. Reviewers check each against `api/CHANGELOG.md`. For a pull request it compares against the PR's base branch, so a stacked PR compares against its parent.
- **The root `go.mod` requires `api v0.0.0`.** `go mod tidy` drops it until some code imports `api`, so there is no `tidy` check yet. WP1's smoke test will make it stick, and its pseudo-version may be rewritten then.
- **Generated Go files keep the proto header**, so the header check passes on them without an exclusion.

## Not done

- **Container images, the umbrella Helm chart, and a containerlab file.** The brief's "Repository skeleton" lists them, but WP0's acceptance criteria do not. `deploy/` is a placeholder.
- **The configuration scheme and dev-mode flag.** Same reason.
- **`CODEOWNERS`.** The HLD mentions it; I have no owners to put in it.
- **Installing containerlab in the e2e job.** The brief says the workflow installs it. It is not needed for the preflight, and WP8 is the first user, so it was left to WP8 rather than adding an install that nothing exercises.

## Open questions and risks

1. **Resolved: the hosted runner's iproute2 is new enough.** I had expected 6.1.0 might reject `flavors next-csid`; it does not.
2. **Action pinning and Node.** Actions are pinned to major tags, not commit SHAs. The run also warned that `actions/checkout@v4` targets Node.js 20, which is deprecated and is being forced to Node 24; a newer major is a follow-up. SHA pinning is the safer practice for a repo that will go public; I couldn't look up verified SHAs offline. Do you want it as a follow-up?
3. **Required checks.** The job names are `changes`, `lint, test, build`, `api (buf, generated code)` and `e2e (preflight)`. Branch protection should reference them once the first run is green.
4. **`api/` header PR.** Comment-only, but still a change to `api/`; it needs your review like any other.
