# deploy/compose

The stack on one machine with Docker Compose. The registry and the TE agent's Endpoint API serve mutual TLS, and the TE agent decides from the policy it gets from the registry (and keeps a copy of on disk). The platform is still dev mode: static tokens and plaintext gRPC, bound to loopback on the host, and the TE agent warns about that at startup. NATS requires mutual TLS from every client, goBMP included.

| Service | What it is | Host port |
| --- | --- | --- |
| `nats` | NATS with JetStream (the bus) | 4222 (mutual TLS) |
| `postgres` | The platform's Postgres, on the Apache AGE image (v0.1 writes plain tables; the graph is v1.0) | none |
| `registry-postgres` | The registry's own plain Postgres (not the AGE image), with its own volume and password | none |
| `platform` | `ddte-platform`: topology service, identity and policy, operator API | 8443 |
| `registry` | `ddte-registry`: intent templates and the color map, bandwidth and group registries, in its own database (`registry-postgres`), which is all it depends on; `-platform` is optional; mTLS, identities from the policy | 8445 |
| `te-agent` | `ddte-te-agent`: the TE agent (the Endpoint API) | 8444 |
| `replay` | `ddte-replay`: publishes a dataset to NATS once and exits | none |
| `ctl` (profile `tools`) | `ddtectl` inside the network | none |
| `gobmp` (profile `live`) | goBMP, the live BGP-LS collector. **Untested with DDTE**; see below | 5000 |

Each DDTE service is its own container; none is replicated. The platform is one process in v0.1. TE agents are stateless and can run more than one, but this file runs one.

## Start

You need Docker with compose, and openssl.

```sh
deploy/dev/gen-dev-config.sh                                  # tokens, policy, certificates
docker compose -f deploy/compose/compose.yaml up --build -d
```

`gen-dev-config.sh` writes `.env`, `policy.yaml` and `certs/` here. All three are ignored by git. It prints nothing secret; the tokens are in `.env`. Run it again with `--force` to change the dataset or make new tokens.

| Option | Default | Meaning |
| --- | --- | --- |
| `--dataset` | `ddte-7-node` | `ddte-7-node`, `srv6-labs-5-node`, `srv6-labs-7-node`, `srv6-labs-7-node-parallel` or `srv6-labs-22` |
| `--src`, `--dest` | `fc00::/16` | the prefixes the endpoint principal may request from and to |
| `--intent-templates` | `plain,low-delay,flex-128,avoid-r05,flex-129,avoid-r06` | the intent templates it may use (the names `ddte-7-node`'s scenarios use; the 5-node lab uses `plain,low-delay,avoid-r2`) |

For the 5-node lab use `--src 2001:db8:aa::/64 --dest 2001:db8:bb::/64`. The `ddte-7-node`, 7 and 22 node datasets advertise loopbacks in `fc00::/16`, so the defaults fit.

## Use it

The platform reads the dataset from NATS as soon as it is up; give it a few seconds. Then, with `ddtectl` built (`make build`), the operator token from `.env` (for the platform) and the operator certificate (for the registry, which serves mTLS only: templates and colors live there, port 8445, which `ddtectl` reaches by default):

```sh
export DDTE_CTL_TOKEN=$(sed -n 's/^DDTE_OPS_TOKEN=//p' deploy/compose/.env)
export DDTE_CTL_TLS_CA=deploy/compose/certs/ca.pem DDTE_CTL_TLS_CERT=deploy/compose/certs/operator-client.pem DDTE_CTL_TLS_KEY=deploy/compose/certs/operator-client.key
bin/ddtectl topology show
bin/ddtectl intent-template create low-delay --flex-algo 128
```

Or without building anything:

```sh
docker compose -f deploy/compose/compose.yaml run --rm ctl topology show
docker compose -f deploy/compose/compose.yaml run --rm ctl intent-template create low-delay --flex-algo 128
```

A path request uses the endpoint's certificate, not the operator's. The TE agent maps it to the `lab-endpoint` principal in the policy and decides the request itself:

```sh
bin/ddtectl path request 2001:db8:bb::2 --intent-template low-delay --source 2001:db8:aa::2 \
  --tls-ca deploy/compose/certs/ca.pem --tls-cert deploy/compose/certs/endpoint-client.pem --tls-key deploy/compose/certs/endpoint-client.key
```

`ddte-agent-linux` takes the same three files (`-tls-ca`, `-tls-cert`, `-tls-key`). The endpoint token in `.env` works only against an agent started with `-dev` and no listener certificate.

To publish the dataset again: `docker compose -f deploy/compose/compose.yaml run --rm replay`. To stop and delete everything, including the stored topology: `docker compose -f deploy/compose/compose.yaml down -v`.

## The smoke test

`deploy/compose/smoke.sh` runs the whole thing with the 5-node dataset, checks that low-delay gives `fc00:1:5::` and avoid-r2 gives `fc00:0:3:5::`, and tears the stack down. CI runs it (`compose.yml`).

## goBMP (live collection)

goBMP connects to NATS over mutual TLS like every other component. `deploy/dev/gen-dev-config.sh` issues it its own certificate (`certs/gobmp.pem`, subject `CN=ddte-dev-gobmp`), and the `gobmp` service gets only that certificate and the CA, not the key the DDTE components share. NATS maps each certificate's subject to a user (`nats.conf`). The goBMP user may publish under `gobmp.>` and call the JetStream create, info and update APIs on the `goBMP` stream, which is how goBMP adds its subjects to the stream; it may subscribe only to its own reply inbox. A client with no certificate, or with a certificate that `nats.conf` does not list, is refused. The smoke test checks both (`lab/tools/natscheck`).

```sh
deploy/dev/gen-dev-config.sh --dataset srv6-labs-22
docker compose -f deploy/compose/compose.yaml --profile live up --build -d nats postgres gobmp platform te-agent
```

Use `--profile live` instead of replay, and point your routers' BMP sessions at port 5000 of this host. Never run both: replay creates the `goBMP` stream with the subject `gobmp.>`, which this goBMP cannot add its own subjects to, so it exits at start with `subject "gobmp.>" overlaps with "gobmp.parsed.*"`. The platform creates the `goBMP` stream when it starts, with limits retention and a maximum message age of 7 days (`nats-stream-max-age`) and a size cap of 1 GiB (`nats-stream-max-bytes`, the oldest messages go first), so a restarted platform replays it from the first message; goBMP then adds its own subjects to it and leaves the retention alone. goBMP's own default (interest retention, 15 minutes) keeps nothing for a platform that is down. If goBMP starts first and the stream is still empty, the platform creates it again; if it already holds messages, the platform stops with an error, and `nats stream rm goBMP` followed by a restart fixes it (the messages are lost). The BMP port is published on the host as 5000; set `DDTE_BMP_PORT` to use another (macOS uses 5000 for AirPlay Receiver). The v0.1 live lab test ran with goBMP's own stream and a plaintext NATS listener, which no longer exists (`docs/handoffs/v0.1.md`; the mutual TLS re-run is in `docs/archive/handoffs/gobmp-nats-mtls.md`).

### goBMP image

goBMP is built and published by its maintainer, so the compose file pins it by digest and never uses `:latest`: `ghcr.io/sbezverk/gobmp@sha256:27aafcaf19fd9f63230c19f88a42e5fdf7e47ea3e20112f47bac059053dd8707`. It is the image of `ghcr.io/sbezverk/gobmp:latest` built on 2026-12-26 at 06:00 UTC, after the upstream merge of NATS and Kafka mutual TLS (pull request 608, 2026-12-25). The image carries no version or revision label, and the binary does not record one. The digest is the index digest; the image is linux/amd64 only, so it runs under emulation on an arm64 host. Options it takes for NATS: `--nats-server=tls://host:4222 --enable-tls --server-ca --client-cert --client-key`. The Docker Hub image `sbezverk/gobmp:latest` was older (2026-11-06) and has no TLS options. To change the pin, pull the new image, check `-h` for the options above, run the compose and Helm smoke tests, and change the digest in `compose.yaml`, `deploy/helm/ddte/values.yaml` and here together; `internal/repocheck` fails the build for a tag or a missing digest.

## Images

`deploy/docker/Dockerfile` builds any binary: a static Go binary on a distroless non-root base, about 30 MB. The `replay` image also carries `lab/datasets`.
