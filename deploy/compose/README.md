# deploy/compose

The v0.1 stack on one machine with Docker Compose. Dev mode only: static tokens and plaintext gRPC between the DDTE components, bound to loopback on the host. NATS runs with mutual TLS, because the platform and the replay collector refuse a non-loopback NATS without it.

| Service | What it is | Host port |
| --- | --- | --- |
| `nats` | NATS with JetStream (the bus) | 4222 (mutual TLS) |
| `postgres` | Postgres on the Apache AGE image (v0.1 writes plain tables; the graph is v1.0) | none |
| `platform` | `ddte-platform`: topology service, identity and policy, operator API | 8443 |
| `te-agent` | `ddte-te-agent`: the TE agent (the Endpoint API) | 8444 |
| `replay` | `ddte-replay`: publishes a dataset to NATS once and exits | none |
| `ctl` (profile `tools`) | `ddtectl` inside the network | none |
| `gobmp` (profile `live`) | goBMP, the live BGP-LS collector. **Untested with DDTE**; see below | 5000 |

Each DDTE service is its own container; none is replicated. The platform is one process in v0.1. TE agents are stateless and can run more than one, but this file runs one.

## Start

You need Docker with compose, and openssl.

```sh
deploy/dev/gen-dev-config.sh --dataset srv6-labs-7-node     # tokens, policy, NATS certificates
docker compose -f deploy/compose/compose.yaml up --build -d
```

`gen-dev-config.sh` writes `.env`, `policy.yaml` and `certs/` here. All three are ignored by git. It prints nothing secret; the tokens are in `.env`. Run it again with `--force` to change the dataset or make new tokens.

| Option | Default | Meaning |
| --- | --- | --- |
| `--dataset` | `srv6-labs-7-node` | `srv6-labs-5-node`, `srv6-labs-7-node`, `srv6-labs-7-node-parallel` or `srv6-labs-22` |
| `--src`, `--dest` | `fc00::/16` | the prefixes the host principal may request from and to |
| `--intent-templates` | `plain,low-delay,avoid-r2` | the intent templates it may use |

For the 5-node lab use `--src 2001:db8:aa::/64 --dest 2001:db8:bb::/64`. The 7 and 22 node datasets advertise loopbacks in `fc00::/16`, so the defaults fit.

## Use it

The platform reads the dataset from NATS as soon as it is up; give it a few seconds. Then, with `ddtectl` built (`make build`) and the operator token from `.env`:

```sh
export DDTE_CTL_TOKEN=$(sed -n 's/^DDTE_OPS_TOKEN=//p' deploy/compose/.env)
bin/ddtectl topology show
bin/ddtectl intent-template create low-delay --flex-algo 128
```

Or without building anything:

```sh
docker compose -f deploy/compose/compose.yaml run --rm ctl topology show
docker compose -f deploy/compose/compose.yaml run --rm ctl intent-template create low-delay --flex-algo 128
```

A path request uses the host token, not the operator token:

```sh
DDTE_CTL_TOKEN=$(sed -n 's/^DDTE_HOST_TOKEN=//p' deploy/compose/.env) \
  bin/ddtectl path request 2001:db8:bb::2 --intent-template low-delay --source 2001:db8:aa::2
```

To publish the dataset again: `docker compose -f deploy/compose/compose.yaml run --rm replay`. To stop and delete everything, including the stored topology: `docker compose -f deploy/compose/compose.yaml down -v`.

## The smoke test

`deploy/compose/smoke.sh` runs the whole thing with the 5-node dataset, checks that low-delay gives `fc00:1:5::` and avoid-r2 gives `fc00:0:3:5::`, and tears the stack down. CI runs it (`compose.yml`).

## goBMP (live collection)

goBMP has no NATS TLS option yet, so it connects to NATS without a certificate. Make the configuration with `deploy/dev/gen-dev-config.sh --gobmp`, which sets `DDTE_NATS_ALLOW_PLAIN=true` in `.env` so NATS accepts clients without a certificate on its one port (the platform and the other DDTE components still present theirs; the port is published on this host's loopback only). Without `--gobmp` NATS requires TLS from every client.

```sh
deploy/dev/gen-dev-config.sh --gobmp --dataset srv6-labs-22
docker compose -f deploy/compose/compose.yaml --profile live up --build -d nats postgres gobmp platform te-agent
```

Use `--profile live` instead of replay, and point your routers' BMP sessions at port 5000 of this host. The platform creates the `goBMP` stream when it starts, with limits retention and a maximum message age of 7 days (`nats-stream-max-age`) and a size cap of 1 GiB (`nats-stream-max-bytes`, the oldest messages go first), so a restarted platform replays it from the first message; goBMP then adds its own subjects to it and leaves the retention alone. goBMP's own default (interest retention, 15 minutes) keeps nothing for a platform that is down. If goBMP starts first and the stream is still empty, the platform creates it again; if it already holds messages, the platform stops with an error, and `nats stream rm goBMP` followed by a restart fixes it (the messages are lost). The v0.1 live lab test ran with goBMP's own stream (`docs/handoffs/v0.1.md`).

## Images

`deploy/docker/Dockerfile` builds any binary: a static Go binary on a distroless non-root base, about 30 MB. The `replay` image also carries `lab/datasets`.
