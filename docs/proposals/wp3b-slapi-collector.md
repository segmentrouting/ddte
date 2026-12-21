# Proposal: the Service Layer collector (WP3b, part 1)

Status: drafted by the agent; the choices below are open to change. Scope: `cmd/dsdn-collector-slapi` and `internal/slapi`. Part 1 builds the collector and its capture mode. The mapping note, the topology adapter, the store change and the replay mode (parts 2 to 4) wait for a capture of the 22-node lab. Sources: the HLD (data collection), the v0.1 brief (WP3b), and the vendored `sl_bgpls_topology.proto`.

## What the collector does

It opens one `SLBgplsTopo.SLBgplsTopoNotifStream` subscription per configured router and forwards every message, unchanged, to NATS JetStream. It normalizes nothing: that is the topology service's SL-API adapter, which is a later part. With `-capture` it also (or only) writes each message to a file, which becomes the lab capture the mapping is designed from and the replay collector's Service Layer input.

## Decisions

1. **One subscription per router, empty match filter.** The request asks for everything. A router is named in the configuration as `name=host:port`. The name becomes part of the NATS subject, so it must be a single token of letters, digits, `-` and `_`.
2. **The stream's own protocol is kept.** The router sends Start, data, End, then updates; after a restart of its BGP-LS process it sends Start, data and End again. The collector forwards each marker as its own message and does not interpret them. Mark and sweep belongs to the topology service, which sees both markers.
3. **NATS layout.** A new JetStream stream `slapi` on subjects `slapi.>`, separate from `goBMP` so neither feed can disturb the other's retention. One NATS message per Service Layer message, subject `slapi.<router>.<kind>` with kind `start`, `data` or `end`, and the payload is the `SLBgplsTopoNotifMsg` in protobuf binary. Headers carry `Dsdn-Router`, `Dsdn-Session` (a counter that increases with each new subscription of that router, so a consumer can tell a restart from a continuation), `Dsdn-Seq` (the message's position within the session, from 1) and `Dsdn-Observed-At` (RFC 3339, UTC). An existing stream is left as it is, as the replay collector does.
4. **Large data messages are split.** NATS rejects a message over its payload limit (1 MiB by default). A data message whose encoded size exceeds `max-message-bytes` (default 512 KiB) is split into several data messages by entries, in order. Consumers already treat data messages as lists of independent entries.
5. **Errors reconnect, they do not stop.** A stream that ends, a gRPC error, or an `ErrStatus` message other than success closes the session; the collector waits (exponential backoff from 1 s to 60 s, reset after a session that delivered an End marker) and subscribes again, which starts a new session. Data already published stays in the stream: the next Start marker is what tells the adapter to mark.
6. **Capture format.** JSON Lines, one record per line: `time`, `router`, `session`, `seq`, `kind` (`connect`, `start`, `data`, `end`, `error`, `disconnect`) and, for message kinds, `message` as protobuf JSON. protobuf JSON keeps the capture readable for the mapping note, and loads back into the same messages, so the replay collector can publish it exactly as the collector would. `connect` and `disconnect` records are written only to the capture; they are not published.
7. **Connection security.** TLS is the default for the router connection (`sl-tls-ca`, and `sl-tls-cert` with `sl-tls-key` for client certificates). `-sl-insecure` allows plaintext for a lab, logs a warning at startup, and is refused toward a non-loopback address unless `-allow-non-loopback` is also set, the same rule as the dev-mode listeners. NATS uses the shared `natsconn` rules: TLS unless loopback. IOS XR's Service Layer port rejects calls without a username and password in the call metadata (found in the lab, 2026-12-21). The collector sends them as the `username` and `password` metadata keys, read only from `DSDN_SLAPI_USERNAME` and `DSDN_SLAPI_PASSWORD` (never a flag or the config file, so they stay out of process listings and files), refuses to send them over plaintext off loopback, and never logs them. `-sl-tls-skip-verify` accepts the self-signed certificate lab routers present, still encrypted, and logs a warning at startup.
8. **Imports.** Any collector, adapter or direct-mode feed that talks to IOS XR may import `third_party/cisco-service-layer`; today that is `internal/slapi` and `cmd/dsdn-collector-slapi`. It never appears in `api/`, `pkg/` or the normalized model. Nothing from it leaves those packages: the NATS payload and the capture are the vendored message, and the adapter converts them later.
9. **Configuration.** Flags, environment (`DSDN_SLAPI_<KEY>`) and a YAML file, through `internal/config`, like the platform. A router list from the environment is comma-separated.

## What this part does not do

No topology adapter, no mapping, no store change, no replay mode, no container image or deployment entry. The brief's gate stands: the mapping is written from a capture.

## Open for the maintainer

- Which router or routers to subscribe to in the 22-node lab, and the Service Layer port and TLS or plaintext settings there.
- Where the IS-IS domain ID comes from. The data carries an `InstanceId` (the RFC 9552 Identifier) and a protocol; the adapter needs to confirm that this plus configuration gives node keys identical to GoBMP's.
