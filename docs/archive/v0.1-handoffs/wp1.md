# WP1 handoff: API

Branch `wp1-api`, stacked on `api-config-headers` (which carries WP0 until PR #4 merges it into `main`).

## What was built

The `v1alpha1` protos and the generated Go code already existed (the API revision, PR #1). WP1 closes the package:

- `internal/apicheck`: a smoke test, run by `make test`, that
  - imports all five generated packages (`common`, `endpoint`, `identity`, `operator`, `topology`) from the **main** module, through the `replace` to `./api`;
  - round-trips a message from each and checks that every gRPC service descriptor is populated;
  - checks that an unset optional measured value (`MetricSummary.delay_us`, `Link.delay_us`) comes back unset, not zero;
  - fails if `api/gen/go` holds a package the test does not cover, so a new API package cannot ship unimported;
  - fails if `common`, `endpoint`, `topology` or `operator` import `dsdn.identity`, which is the rule in `api/AGENTS.md`.
- A `go mod tidy is clean` step in the `go` CI job, for both modules. WP0 could not have one, because nothing imported `api` and tidy would have dropped the requirement. The root `go.mod` now requires `google.golang.org/protobuf` and has `api v0.0.0` resolved through the `replace`.

No proto changed, so there is no `api/` change in this PR.

## Acceptance criteria

| Criterion | Evidence |
| --- | --- |
| `v1alpha1` protos pass `buf lint` | CI `api (buf, generated code)` step `buf lint` |
| Go code generated and importable | CI step "Generated code is up to date" (`make generate`, then no diff in `api/gen`); `internal/apicheck` imports it from the main module in `make test` |
| `buf breaking` runs in CI | CI step "buf breaking against the base branch", with `subdir=api`. I ran the same command locally and confirmed it detects a renamed field |

All three passed in CI on PR #5: `lint, test, build` (which runs `internal/apicheck` and the `go mod tidy` check) and `api (buf, generated code)`, with `changes` and `e2e (preflight)` also green.

## Decisions the brief did not specify

- **The smoke test lives in `internal/apicheck`**, in the main module, because "importable through the replace" can only be shown from there. `api/` has no test that does this.
- **`buf breaking` warns, it does not fail**, as set in WP0. `v1alpha1` allows breaks, so a reviewer checks each against `api/CHANGELOG.md`. The step does run and does detect breaks. If you want it to fail unless the CHANGELOG changed in the same PR, that is a small addition.
- **For a stacked PR, `buf breaking` compares against the PR's base branch**, not `main`.

## Not done

- No new protos or proto changes. The API is the revision you approved.
- No Go tests inside `api/`. The generated code is tested through the main module.

## Open questions

None for WP1. One process note: PR #3 (WP0) was merged into its base branch `api-config-headers` after #2 had merged into `main`, so WP0 never reached `main`. PR #4 carries it. WP1 is stacked on that branch, so merge #4 first, then retarget this PR to `main`. Merging the stack bottom-up and retargeting each PR's base before merging avoids this.
