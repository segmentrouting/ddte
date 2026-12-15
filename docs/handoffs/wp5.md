# WP5 handoff: identity and operator API, dev mode

Branch `wp5-identity-operator`, one PR against `main`. The two small api changes it needed landed first as PR #11 (`warnings`) and PR #12 (`pending`); this PR changes no proto.

## What was built

- `cmd/dsdn-platform` and `internal/platform`: the platform binary. It serves the internal `IdentityService`, `AttributeService` and `ConstraintProfileService` on one gRPC listener. It runs in dev mode only; without `-dev` it refuses to start. Dev mode binds to loopback (an empty or wildcard host counts as non-loopback), needs `-allow-non-loopback` to listen elsewhere, and logs a `DEV MODE` warning at startup.
- `internal/config`: a small loader for flags over environment over config file (`DSDN_PLATFORM_<KEY>`). `dsdn-replay` has its own copy of the same logic; moving it onto this package is a follow-up.
- `internal/identity`:
  - `policy.go`: the static policy file (schema below), validated at load; unknown fields are errors.
  - `service.go`: `Authenticate` and `Authorize`. A denial is `allowed=false` with `REASON_OUT_OF_POLICY` and the policy version, with no rule named, in the response or in the audit log.
  - `interceptor.go`: the single place identity is read (`authorization: Bearer <token>`). Unary and stream interceptors put the caller in the context. The identity service itself is exempt (it is the thing that checks credentials, and is internal and mTLS-only in v1); every `dsdn.operator.v1alpha1` method needs the operator role.
- `internal/operator`: the attribute registry, value store and constraint profiles, in memory behind a `Store` (Postgres arrives with WP3). Validation at the API boundary, all-or-nothing value batches, provenance filled in (source, collection time, default TTL, confidence 1).
- `pkg/constraints`: the CEL environment built from the registry (`NewEnv`) and `CheckProfile`. It rejects unknown attributes, type errors, a filter that is not bool and a cost that is not numeric. It warns on a fail-open attribute read without `has()`. A node expression sees only node attributes and a link expression only link attributes.
- `deploy/dev/policy.example.yaml`: an example policy with placeholder hashes.
- New dependency: `cel.dev/cel-go` v0.33.4 (Apache-2.0; the tech stack names `cel-go`, and the module path has moved to `cel.dev`). Transitive additions are Apache-2.0 or BSD-3-Clause (`cel.dev/expr`, `antlr4-go/antlr`, `go.yaml.in/yaml`, `x/exp`, `genproto`).

### Policy file schema

```yaml
version: 1                      # reported in every decision
principals:
  - id: lab-host-1              # principal_id, safe to log
    token_sha256: <64 hex>      # SHA-256 of the token; the file holds no credential
    tenant: lab
    tier: operator_managed      # or tenant_managed, untrusted
    groups: []
    allowed_profiles: [low-latency]
    allowed_destination_prefixes: ["fc00:0:16::/48"]
    allowed_source_prefixes: ["fc00:0:1::/48"]
    attachment_node_key: ""
    operator: false             # may call the operator API
```

## How each acceptance criterion is met

| Criterion | Evidence |
| --- | --- |
| Static-token identity mapped to a tenant | `TestWP5Acceptance/static_token_maps_to_a_tenant` over real gRPC: the token resolves to tenant `acme`; a wrong token is `UNAUTHENTICATED` |
| Register an attribute, set values, create a constraint profile | `TestWP5Acceptance/operator_registers_...`; the profile's CEL is checked against the registry, and a profile naming an unregistered attribute is `INVALID_ARGUMENT`; the response carries `pending=1, applied=0`. Detail tests are in `internal/operator` and `pkg/constraints` |
| A request outside policy is denied with `OUT_OF_POLICY` | `TestWP5Acceptance/request_outside_policy...` (other profile, other destination: `allowed=false`, `REASON_OUT_OF_POLICY`); `TestAuthorize` covers every rule; an operator call by a non-operator is `PERMISSION_DENIED` carrying an `OUT_OF_POLICY` detail |

Also covered: no token appears in any log (`TestDecisionsNeverLogCredentials`, and the log check in the acceptance test), loopback refusal and flag/env/file precedence (`TestParseConfig`).

Mutation checks I ran, each caught: removing the prefix-length check in `coversPrefix`, skipping the operator-role check, ignoring the group check, dropping the fail-open warning, disabling the loopback check. The first one was not caught at first; a test case with a wider prefix at the same network address was added.

## Decisions the brief did not specify

All are in `docs/open-questions.md` (rows dated 2026-12-14, WP5). Settled with you:

1. `SetAttributeValuesResponse.pending` was added in PR #12. With no topology, every value is held and counted as `pending`, and `applied` is 0 until WP3 can match element keys.
2. `CreateConstraintProfileResponse.warnings` was added in PR #11, and the service returns the warnings (and logs them).
3. A principal with no `allowed_source_prefixes` is denied a session until WP6 can resolve the attachment node through the topology service. You agreed deny is the right interim behavior.

Smaller ones: the operator role lives in the policy file, not the `Principal` message; limits on names, batch size and expression length; attributes and profiles are global, not per tenant; the first list of CEL built-in fields is mine and WP4 reviews it.

## Not done, on purpose

- Postgres storage and the pending-value mechanism (WP3).
- Runtime CEL evaluation, staleness and `docs/cel-environment.md` (WP4).
- TLS or mTLS: dev mode is plaintext on loopback. Production identity is v1.
- A bandwidth quota: the `Principal` message has none, so bandwidth is not checked.

## CI results

All passed on PR #10: `lint, test, build` (includes `make lint`, the acceptance test and the `go mod tidy` check), `e2e (preflight)` and `changes`. `api (buf, generated code)` was skipped by the path filter, since no proto changed.
