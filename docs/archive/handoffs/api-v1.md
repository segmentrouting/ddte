# Roadmap 19 handoff: the v1.0 endpoint and registry API

Roadmap sub-project 19. Two pull requests: the proposal (#92, with a follow-up #93) and the `api/` change (#94). Both are merged.

## What was built

- `docs/archive/proposals/endpoint-registry-api.md`: the proposal, revised to the maintainer's decisions in `docs/design/registry.md` and `docs/design/apis.md`.
- `api/`: SR Policy, candidate-path, association and reservation types in `ddte.common`; color, priorities, association, weights and `ReservePaths` in `ddte.endpoint`; the new `ddte.registry.v1alpha1` package (bandwidth, group, templates and the color map, operator views); and the internal `ddte.agentinternal.v1alpha1` relay service. `IntentTemplateService` moved from `ddte.operator` to `ddte.registry`.
- Go callers of the moved types changed mechanically; `internal/apicheck` covers the two new packages and a test decodes a v0.1 `PathRequest`.

## What is not done

- **No server implements the new calls.** The TE agent answers `ReservePaths` and the new fields with the generated unimplemented defaults. Sub-projects 20 (`ddte-registry`) and 21 (DDTE v1.0 features) build them.
- **The platform still serves `IntentTemplateService`** under its new package name, in `internal/operator`. Sub-project 20 moves it into `ddte-registry`.
- **The link-key test** (same-hour Service Layer and GoBMP captures give identical link keys) moved to sub-project 1a, which builds the adapter it needs.

## Things to know

- `PROTOCOL_ORIGIN_APPLICATION = 128` is outside RFC 9256's registry; it is a DDTE value for paths programmed through the Service Layer API.
- A weight of 0 on the wire means unset (1); servers never send 0 to a headend.
- Decisions that changed the design live in the design documents, not here.
