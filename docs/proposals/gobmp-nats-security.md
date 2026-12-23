# Proposal: GoBMP connection to NATS without TLS

Status: scope only. Roadmap sub-project 23; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

GoBMP connects to NATS without TLS by default today, so the compose stack and the Helm chart set `allow_non_tls` when GoBMP is enabled (`docs/decisions.md`, 2026-12-23). That leaves the platform's NATS accepting plaintext clients on the bus. v1.0 closes it with one of two changes: TLS in GoBMP's NATS client, made upstream with GoBMP's maintainer (tracked in `docs/open-questions.md`); or a NATS account for GoBMP that may only publish to `gobmp.>`, so a plaintext client can never read or write anything else. The account route needs a check first: GoBMP creates the `goBMP` stream itself, so the account may also need the JetStream permissions to do that, or DDTE creates the stream and GoBMP only publishes.

## Depends on

GoBMP upstream for the TLS route; none for the account route.

## Acceptance criteria

With the chosen change, NATS requires TLS for every DDTE component, and the GoBMP connection is either TLS or confined to publishing on `gobmp.>`; a test shows a plaintext client cannot read other subjects or publish outside `gobmp.>`; the compose stack and chart no longer enable plaintext for the whole server.
