# Changelog

All notable changes to the DDTE API are recorded here. `v1alpha1` packages may change incompatibly; every breaking change is listed under its release.

## Unreleased

### Changed

- Renamed the related-requests group to association group, and the endpoint group to security group (SGT), following draft-sidor-spring-ddte. Field numbers are unchanged. Association group: `endpoint.GroupRequest`, `GroupResponse` and `GroupMember` are now `AssociationGroupRequest`, `AssociationGroupResponse` and `AssociationGroupMember`; `SessionRequest.group_request` (4) and `SessionResponse.group_response` (4) are now `association_group_request` and `association_group_response`; `identity.GroupAuthorization` is now `AssociationGroupAuthorization`, and `AuthorizeRequest.group` (4) is now `association_group`. Security group: `identity.Principal.groups` (4) is now `security_groups`; `endpoint.PathRequest.group` (5) and `identity.PathAuthorization.group` (6) are now `security_group`. `MemberPath` is unchanged. Wire-compatible for binary protobuf; breaking for generated code and JSON. Allowed in `v1alpha1`.
- Renamed constraint profile to intent template, following draft-sidor-spring-ddte. `common.ConstraintProfileRef` is now `IntentTemplateRef`. Fields typed with it that were named `profile` (`common.PathResult` 10, `endpoint.InstalledPath` 6, `endpoint.PathRequest` 3, `endpoint.GroupRequest` 4, `identity.PathAuthorization` 1, `identity.GroupAuthorization` 2) are now `intent_template`, with the same field numbers. `identity.Principal.allowed_profiles` is now `allowed_intent_templates` (5). In `operator`, `ConstraintProfileService` is now `IntentTemplateService`, `ConstraintProfile` is `IntentTemplate`, and the RPCs and messages follow (`CreateConstraintProfile` is `CreateIntentTemplate`, `ListConstraintProfiles` is `ListIntentTemplates`, and so on); their `profile` and `profiles` fields are `intent_template` and `intent_templates`. Wire-compatible for binary protobuf because the field numbers are unchanged; breaking for generated code, JSON and gRPC method names. Allowed in `v1alpha1`.
- Renamed the project from DSDN to DDTE. Proto packages `dsdn.*.v1alpha1` are now `ddte.*.v1alpha1`, the Go module is `github.com/segmentrouting/ddte`, and attribute keys and metadata that carried the old prefix carry `ddte`. No field or message changed; `buf breaking` reports only the removal of the `dsdn/` files. Breaking for every client of the draft API (generated code and wire type names), allowed in `v1alpha1`.

### Added

- `common.Reason.REASON_INVALID_REQUEST` (10) and `REASON_RESOURCE_EXHAUSTED` (11), so a malformed request or a reached quota or rate limit can be a typed per-request error on the Session stream and not only a gRPC status. The `ErrorDetail` comment now lists their status codes (INVALID_ARGUMENT, RESOURCE_EXHAUSTED) and no longer says these failures carry no ErrorDetail. Additive; not breaking.
- `endpoint.InstalledPath.bandwidth_bps` (`optional`): the bandwidth the path was requested with, so a Replay can reproduce a reservation-style encoding. Additive; not breaking.
- Initial `v1alpha1` draft: `ddte.common`, `ddte.endpoint`, `ddte.topology` and `ddte.operator`.
- `ddte.identity.v1alpha1` (internal-only): `IdentityService` with `Authenticate` and `Authorize`, `Principal`, `TrustTier`. Not exposed through any gateway; `common` and `endpoint` never import it.
- `endpoint.Hello.source_addresses` and `endpoint.PathRequest.source_address`: the endpoint declares its data-plane source addresses and may name one per request.
- `common.PathResult` and `endpoint.InstalledPath`: `destination_prefix`, `intent_template` and `source_address`, so an endpoint can install a route and an agent can recompute after `Replay`. Additive; not breaking.
- `topology.Link.application_attributes` (`LinkApplicationAttributes`, `LinkApplication`): per-application link attributes from ASLA, including the Flex-Algo affinity as admin-group and extended admin-group bits. `admin_group` stays as the legacy field.
- `topology.Prefix.prefix_class` (`PrefixClass`): loopback, SRv6 locator, point-to-point or other, so prefixes are classified instead of dropped at ingest.
- `topology.PrefixAdvertisement.source` (`IgpPrefixAttributes`, `BgpPrefixAttributes`, `RibView`): IGP re-advertisement flag and level; for BGP the peer address, next hop, AS path, local preference, origin AS with a derived marker, and the BMP RIB view. The key is prefix + advertiser + peer. Every advertisement is kept; best path is chosen at computation time.
- `topology.BgpPeeringLink.sources` (`PeeringSource`): which sources contributed, BGP-LS EPE and the peer session.
- `endpoint.RequestPathRequest.source_addresses`: the unary form is stateless, so it carries the source addresses (and the existing `capabilities`) that `Hello` carries on the stream. Documents that "declare once" applies to the `Session` stream only.
- `common.Reason.REASON_UNIMPLEMENTED` (9): the agent does not implement the request.
- `topology.LinkApplicationAttributes`: `te_metric`, `delay_min_us`, `delay_max_us` (all `optional`), `srlgs` and `user_defined_applications`. Flex-Algo computes on the delay in its ASLA entry. An empty applications list means the attributes apply to all applications (RFC 8919). The standard mask bits are recorded beside `LinkApplication`: RSVP-TE 0x80, SR Policy 0x40, LFA 0x20, Flex-Algo 0x10.

- `operator.CreateIntentTemplateResponse.warnings`: advisory messages from creating an intent template, such as a fail-open attribute used without `has()`. Additive; not breaking.

- `operator.SetAttributeValuesResponse.pending`: values held for elements not yet in the topology; `applied` counts only values on elements that exist. Additive; not breaking.

- `topology.Prefix.attributes`: operator-assigned attribute values on prefixes, matching `BgpNode.attributes`, so an attribute registered for prefixes has somewhere to live. Additive; not breaking.
- `topology.BgpNode.attributes`: operator-assigned attribute values, so an attribute registered for BGP nodes has somewhere to live. Additive; not breaking.
- `topology.WatchChangesRequest.from_sequence` is documented as inclusive (the first sequence wanted), resolving a contradiction with `GetSnapshot`, which says to apply changes from the snapshot's sequence + 1. A from_sequence the retained log no longer reaches, or beyond the latest, fails with `OUT_OF_RANGE`. Comment-only; no wire change.

- `operator.AttributeType.ATTRIBUTE_TYPE_STRING_LIST` and `common.AttributeValue.string_list_value` (`common.StringList`): a list-of-strings attribute, such as the countries a link traverses. The TE scenario set needs it. Additive; not breaking.

- `operator.IntentTemplate.exact`: the path must be enforced hop by hop (compliance exactness, SRv6 encoding rule 6). Needed so an intent template can ask for it; the scenario g11 cannot be requested without it. Additive; not breaking.

- `api/go.mod` (`github.com/segmentrouting/ddte/api`), pinned protoc-gen-go and protoc-gen-go-grpc through `api/tools/tools.go`, local plugins in `buf.gen.yaml`, and the generated Go code in `api/gen/go/`. Not an API change.

### Changed (breaking)

Presence semantics: measured and optional scalars become proto3 `optional`, so unset means unknown, never zero. The wire format is unchanged; `buf breaking` reports each as a cardinality change, and generated Go fields become pointers.

- `topology.PrefixAdvertisement.metric` becomes `optional`: an advertisement with no reported metric has none, never zero. The wire format is unchanged; `buf breaking` reports a cardinality change and the generated Go field becomes a pointer.

- `topology.Link`: `local_link_id`, `remote_link_id`, `te_metric`, `delay_us`, `delay_min_us`, `delay_max_us`, `delay_variation_us`, `max_bandwidth_bps`, `reservable_bandwidth_bps` and `admin_group` are now `optional`.
- `topology.Node`: `max_sid_depth` is now `optional`.
- `common.MetricSummary`: `te_metric` and `delay_us` are now `optional`; unset when any link on the path lacks the value.
- `endpoint.PathRequest`: `bandwidth_bps` is now `optional`.
- `endpoint.LeaseRenewal`: `observed_bps` is now `optional`.

Peer SID:

- `topology.BgpPeeringLink`: `peer_node_sid` (field 8) is removed, and its number and name are reserved. It is replaced by the `peer_sid` oneof: `peer_node_mpls_label` (9) or `peer_node_srv6_sid` (10). The lab's EPE links carry MPLS labels, which cannot be used in an SRv6 carrier.

Poll sequence:

- `endpoint.PollUpdatesRequest`: `since_sequence` (field 2) is removed, and its number and name are reserved. It is replaced by `since_topology_sequence` (3). `endpoint.PollUpdatesResponse`: `sequence` (field 2) is removed, and its number and name are reserved. It is replaced by `topology_sequence` (3). The sequence is the topology sequence, so any agent can answer a poll without per-endpoint state.

### Documented (no schema change)

- `endpoint.PathUpdate`: for a replace, `path_id` is the installed path being replaced and `replacement` carries a new `path_id` and lease, so both are valid at once (make before break). A path ID is never reused.
- `common.ErrorDetail`: proposed mapping from each `Reason` to a gRPC status code, and where an error travels (inside the response in a `Session` stream; in the status details on a unary call). Awaiting maintainer review.
- `endpoint.AssociationGroupRequest`: v0.1 agents do not implement it and answer with an `AssociationGroupResponse` whose error is the new `REASON_UNIMPLEMENTED`.
- `endpoint.PollUpdatesRequest`: every listed path is recomputed and re-authorized against current topology, policy version and lease state on each poll. The topology sequence only lets the agent skip unchanged topology work; policy changes, lease expiry, preemption and draining do not move it.
- `topology.BgpPrefixAttributes.as_path`: AS_SET segments are flattened into the sequence; acceptable for v0.1.
