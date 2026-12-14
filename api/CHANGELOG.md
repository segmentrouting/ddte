# Changelog

All notable changes to the DSDN API are recorded here. `v1alpha1` packages may change incompatibly; every breaking change is listed under its release.

## Unreleased

### Added

- Initial `v1alpha1` draft: `dsdn.common`, `dsdn.endpoint`, `dsdn.topology` and `dsdn.operator`.
- `dsdn.identity.v1alpha1` (internal-only): `IdentityService` with `Authenticate` and `Authorize`, `Principal`, `TrustTier`. Not exposed through any gateway; `common` and `endpoint` never import it.
- `endpoint.Hello.source_addresses` and `endpoint.PathRequest.source_address`: the endpoint declares its data-plane source addresses and may name one per request.
- `common.PathResult` and `endpoint.InstalledPath`: `destination_prefix`, `profile` and `source_address`, so an endpoint can install a route and an agent can recompute after `Replay`. Additive; not breaking.
