# Proposal: GoBMP connection to NATS over mutual TLS

Status: built. Roadmap sub-project 23; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup. The decision is in `docs/decisions.md` (2026-12-28), and the handoff, with the live lab checklist, is `docs/archive/handoffs/gobmp-nats-mtls.md`.

## Scope

GoBMP's NATS client gained TLS and mutual TLS options upstream (`--enable-tls`, `--server-ca`, `--client-cert`, `--client-key`; pull request 608, merged 2026-12-25). The compose stack and the Helm chart now start GoBMP with its own client certificate, like every other component, and the plain-client path is removed: no `allow_non_tls`, no `DDTE_NATS_ALLOW_PLAIN`, no `nats.allowPlainClients`, and no plain option in `gen-dev-config.sh`.

As defense in depth, NATS maps each client certificate's subject to a user (`verify_and_map`), and GoBMP's user may only publish under `gobmp.>`, call the JetStream create, info and update APIs on the `goBMP` stream (the calls GoBMP makes to add its subjects to the stream) and subscribe to its reply inbox. A certificate that no user names is refused. The goBMP image is pinned by digest, never `:latest`, and `internal/repocheck` enforces it.

## Depends on

GoBMP upstream (done).

## Acceptance criteria

NATS requires a client certificate from every client, GoBMP included. The compose and Helm smoke tests run with GoBMP enabled over mutual TLS and show that a client without a certificate is refused, that GoBMP's certificate may publish under `gobmp.>` and read the `goBMP` stream, and that it is refused everything else (`lab/tools/natscheck`). The maintainer ran the live lab test with GoBMP over mutual TLS on 2026-12-28: the access check passed and the topology matched v0.1, before and after a platform restart (the results are in the handoff).
