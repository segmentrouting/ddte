# AGENTS.md — api/

Rules for `api/`, in addition to the root `AGENTS.md`.

- **Contents:** protobuf definitions for every DSDN API surface (`dsdn.common`, `dsdn.endpoint`, `dsdn.topology`, `dsdn.operator`, `dsdn.identity`, all `v1alpha1`), buf configuration, and generated Go code in `gen/go/`.
- **Module:** `api/` is its own Go module, `github.com/segmentrouting/dsdn/api`, so third-party endpoint agents can import the generated code without the rest of DSDN.
- **Commands** (run from `api/`, or through the root Makefile): `buf lint`, `make generate` from the repository root (it runs `buf generate` with the pinned local plugins), and `buf breaking --against '../.git#branch=main,subdir=api'`.
- **Every message and field change is reviewed by the maintainer before merge.** Lint-only fixes are listed in the PR.
- **Generator versions are pinned in `api/go.mod`** through `api/tools/tools.go`, and `buf.gen.yaml` runs them with `go run`. Do not switch to remote plugins. Bump a version only in its own change, and regenerate in the same PR.
- **Never edit generated code by hand.** Change the `.proto` and regenerate. Generated code is committed.
- **Note every breaking `v1alpha1` change** in `api/CHANGELOG.md`.
- **Never reuse a field number or name.** When a field is removed or renamed, `reserve` its number and its name, even in `v1alpha1`.
- **`dsdn.identity` is internal-only.** `dsdn.common` and `dsdn.endpoint` never import it, and no API gateway exposes it. It is served only between platform services and app agents.
- **Package names match directories:** `dsdn.endpoint.v1alpha1` lives in `proto/dsdn/endpoint/v1alpha1/`.
