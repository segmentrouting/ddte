# Changelog

All notable changes to the DSDN API are recorded here. `v1alpha1` packages may change incompatibly; every breaking change is listed under its release.

## Unreleased

### Added

- Initial `v1alpha1` draft: `dsdn.common`, `dsdn.endpoint`, `dsdn.topology` and `dsdn.operator`.
- `dsdn.identity.v1alpha1` (internal-only): `IdentityService` with `Authenticate` and `Authorize`, `Principal`, `TrustTier`. Not exposed through any gateway; `common` and `endpoint` never import it.
- `endpoint.Hello.source_addresses` and `endpoint.PathRequest.source_address`: the endpoint declares its data-plane source addresses and may name one per request.
- `common.PathResult` and `endpoint.InstalledPath`: `destination_prefix`, `profile` and `source_address`, so an endpoint can install a route and an agent can recompute after `Replay`. Additive; not breaking.

### Changed (breaking)

Presence semantics: measured and optional scalars become proto3 `optional`, so unset means unknown, never zero. The wire format is unchanged; `buf breaking` reports each as a cardinality change, and generated Go fields become pointers.

- `topology.Link`: `local_link_id`, `remote_link_id`, `te_metric`, `delay_us`, `delay_min_us`, `delay_max_us`, `delay_variation_us`, `max_bandwidth_bps`, `reservable_bandwidth_bps` and `admin_group` are now `optional`.
- `topology.Node`: `max_sid_depth` is now `optional`.
- `common.MetricSummary`: `te_metric` and `delay_us` are now `optional`; unset when any link on the path lacks the value.
- `endpoint.PathRequest`: `bandwidth_bps` is now `optional`.
- `endpoint.LeaseRenewal`: `observed_bps` is now `optional`.
