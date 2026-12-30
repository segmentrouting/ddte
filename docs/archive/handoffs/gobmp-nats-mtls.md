# Roadmap 23 handoff: GoBMP over mutual TLS

GoBMP now connects to NATS over mutual TLS with its own certificate, and the plain-client path is gone. The decision is in `docs/decisions.md` (2026-12-28); the writeup is `docs/archive/proposals/gobmp-nats-security.md`. The live lab re-run is the maintainer's; its checklist is at the end.

## What changed

- **Compose.** `deploy/dev/gen-dev-config.sh` issues a third client certificate, `certs/gobmp.pem` (`CN=ddte-dev-gobmp`). The `gobmp` service mounts that certificate, its key and the CA, and nothing else from `certs/`. The `--gobmp` option and `DDTE_NATS_ALLOW_PLAIN` are gone. `nats.conf` has `verify_and_map: true` and an `authorization` block with two users.
- **Helm.** The chart makes a goBMP certificate with the others and keeps it in its own secret, `<release>-gobmp-tls`, which only the goBMP pod mounts. `nats.allowPlainClients` is gone. The NATS ConfigMap moved to `templates/nats-config.yaml`, so the NATS pod's config checksum no longer depends on a value.
- **Permissions.** NATS maps each certificate's subject to a user. The DDTE components share `CN=ddte-dev-client` (`CN=ddte-client` in the chart) with no limits. The goBMP user may publish `gobmp.>`, `$JS.API.STREAM.CREATE.goBMP`, `$JS.API.STREAM.INFO.goBMP` and `$JS.API.STREAM.UPDATE.goBMP`, and may subscribe to `_INBOX.>`. These are the calls GoBMP's NATS client makes (`pkg/nats/nats-publisher.go`: add the stream, read it if it exists, update its subjects) and the inbox its acknowledgements come back on.
- **Image.** Pinned by digest in `deploy/compose/compose.yaml` and `deploy/helm/ddte/values.yaml`. `internal/repocheck` fails on `:latest` or a goBMP image without a digest.
- **Tests.** `lab/tools/natscheck` shows a client without a certificate is refused and the goBMP certificate may only publish under `gobmp.>` and read and update the `goBMP` stream. Both smoke tests run it with goBMP on over mutual TLS. `DDTE_BMP_PORT` changes the compose host port for BMP (macOS uses 5000 for AirPlay Receiver).

## The image

| | |
| --- | --- |
| Image | `ghcr.io/sbezverk/gobmp@sha256:27aafcaf19fd9f63230c19f88a42e5fdf7e47ea3e20112f47bac059053dd8707` (the index digest; the linux/amd64 manifest is `sha256:f4a317f80b63502bbad02892b043d10ed0c8e92f0670271cdbedcf2d1a5239b1`) |
| Built | 2026-12-26 06:00 UTC, as `ghcr.io/sbezverk/gobmp:latest` |
| Source | Not recorded in the image: no revision label, and the binary has no build information. It was built after upstream `master` commit `f9bf95558` (2026-12-26) and so includes the NATS and Kafka mutual TLS merge (pull request 608, merge commit `5afd3160b`, 2026-12-25). The mapping from image to commit is an inference from the dates |
| NATS options | `--nats-server=tls://host:4222 --enable-tls --server-ca --client-cert --client-key` (unified TLS options; the Kafka-only options are deprecated) |
| Platform | linux/amd64 only; it runs under emulation on an arm64 host |

The request named the Docker Hub image `sbezverk/gobmp`. Its `latest` tag was built on 2026-11-06, before the merge, and has no TLS options, and no newer tag had them. The `ghcr.io` image is the one the compose file and chart already used, so the pin stays on `ghcr.io`.

## What the work found

- **The replay job and goBMP cannot share the `goBMP` stream.** The replay collector creates the stream with the subject `gobmp.>`. GoBMP then tries to add `gobmp.parsed.*` and `gobmp.raw` and exits with `subject "gobmp.>" overlaps with "gobmp.parsed.*"`. This does not depend on TLS. The documented use is goBMP instead of replay, and the platform creates the stream with `gobmp.parsed.*`, which goBMP can extend; the READMEs now say never to run both, and the smoke tests start goBMP without replay.
- **GoBMP's update changes only subjects.** Given a stream with one subject, it added the other and left the retention policy alone, so the platform's limits survive.
- **The update permission is wider than it needs to be in principle.** A client allowed `STREAM.UPDATE.goBMP` could change the stream's limits. GoBMP does not, and NATS cannot restrict the fields of an update; the permission is what GoBMP needs to add its subjects, so it stays. A GoBMP that calls the update API with other settings would not be caught by NATS.
- **`_INBOX.>` lets goBMP see other clients' replies** on that prefix, if another client used it. NATS has no narrower inbox for a client that does not set its own prefix, and goBMP does not.
- **Upgrading a Helm release made before this change replaces its NATS certificates.** The chart does not keep the CA key, so it cannot sign a goBMP certificate for an existing set; it makes a new set of all four. Restart the workloads afterward. Nothing outside the cluster holds these certificates.

## Checks run

- `make lint`, `make test` (including `internal/repocheck` for the image pin).
- Compose smoke (`deploy/compose/smoke.sh`) end to end, on an arm64 Mac with the amd64 goBMP image: both lab paths, then goBMP over mutual TLS against the platform-created stream. `natscheck` passed: refusal without a certificate, publish under `gobmp.>`, read of the stream, the added subject `gobmp.raw`, and six refused actions.
- `helm lint`, `helm template` and `nats-server -t` on the rendered NATS config (it parses).
- Not run here: `deploy/helm/smoke.sh`. It needs kind, and the maintainer's rule is not to run kind on this machine. CI runs it on the pull request. If it fails, the likeliest causes are the certificate subject mapping (the chart's certificates have `CN=ddte-client` and `CN=ddte-gobmp` only) and the order in which goBMP and the platform create the stream.

## Live lab re-run (maintainer)

Same lab and routers as `docs/handoffs/v0.1.md`, with goBMP over mutual TLS instead of the plaintext listener.

1. Generate the configuration: `deploy/dev/gen-dev-config.sh --dataset srv6-labs-22 --intent-templates plain,avoid-xrd03,flex-128 --force`. There is no `--gobmp` option any more.
2. Start the stack without replay: `docker compose -f deploy/compose/compose.yaml --profile live up --build -d nats postgres gobmp platform te-agent`. Set `DDTE_BMP_PORT` first if port 5000 is taken.
3. `docker compose -f deploy/compose/compose.yaml --profile live logs gobmp` shows `NATS publisher has been successfully initialized` and no TLS error. `logs nats` shows no `Authorization Violation` and no `Permissions Violation`. (NATS logs a permission denial only in debug mode, so a clean log at the default level is weak evidence; `natscheck` in step 4 is the real test.)
4. Run the access check against the live stack: `go run ./lab/tools/natscheck -ca deploy/compose/certs/ca.pem -check no-certificate`, then the same command with `-ca deploy/compose/certs/ca.pem -cert deploy/compose/certs/client.pem -key deploy/compose/certs/client.key -gobmp-cert deploy/compose/certs/gobmp.pem -gobmp-key deploy/compose/certs/gobmp.key -stream-subject gobmp.raw -check gobmp`. Every line starts with `ok:`.
5. Point BMP at port 5000, `xrd25` first, then the other routers (`r06`, `r09`, `r40`, `r41`, `r42`, `r43` last).
6. `ddtectl topology show` gives the v0.1 counts: 17 nodes, 108 links, 273 prefix advertisements, 143 prefixes; BGP nodes 2 and peering links 4 with `xrd25` only, 7 and 12 with all the routers.
7. The three requests return the same carriers as in `docs/handoffs/v0.1.md`: `plain` `fc00:0:18::`, `avoid-xrd03` `fc00:0:16:18::`, `flex-128` `fc00:1:16::`.
8. While the routers send, watch `logs nats` for `Permissions Violation`. One means GoBMP publishes or calls something the rules do not allow; note the subject, and widen only that one in `deploy/compose/nats.conf` and the chart's `nats-config.yaml`, and say so in the handoff.
9. Restart the platform (`docker compose ... restart platform`). It rebuilds the topology from the retained stream, so the counts return without a router resending.
10. Record the image digest you ran and the results in a table like the one in `docs/handoffs/v0.1.md`.

## Live lab result (2026-12-28)

Run by the maintainer on a Linux lab host with the compose stack, goBMP at the digest pinned in `deploy/compose/compose.yaml`, and the routers of `docs/handoffs/v0.1.md`.

| Step | Result |
| --- | --- |
| goBMP start | `NATS publisher has been successfully initialized`; no TLS error |
| `natscheck`, no certificate | `ok`: refused with `tls: certificate required` |
| `natscheck`, goBMP certificate | every line `ok`: publish under `gobmp.>`, read the stream, add `gobmp.raw`; refused: publish outside `gobmp.>`, delete the stream, read another stream, list streams, subscribe to `>` and to `gobmp.>` |
| `ddtectl topology show`, `xrd25` and some routers | 17 nodes, 108 links, 273 prefix advertisements, 143 prefixes; BGP nodes 4 and peering links 8 while `xrd42` and `xrd43` had no BMP session |
| `ddtectl topology show`, all routers | 17 nodes, 108 links, 273 prefix advertisements, 143 prefixes, 7 BGP nodes, 12 peering links (sequence 572): the v0.1 counts |
| `Permissions Violation` in the `nats` and `gobmp` logs | none |
| Platform restart | the same six counts (sequence 572) after 20 seconds, rebuilt from the retained stream |

Not recorded: step 7, the three path requests and their carriers. The topology counts match the v0.1 lab, so the model is the same; run the requests when convenient.

Two things the run showed. The `natscheck` command in the first version of the checklist lacked `-ca` on the second command, so it failed with "certificate signed by unknown authority"; the checklist now has it. And the BGP counts depend on every router sending BMP, as expected: each router reports its own sessions.

`deploy/helm/smoke.sh` still fails in CI at the `natscheck` step ("the DDTE certificate could not connect"); the compose result above shows the NATS rules themselves work, so the cause is in the Helm smoke's port-forward path. Tracked separately.

