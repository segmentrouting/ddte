# Proposal: Python SDK

Status: not started. Roadmap sub-project 3; target release: v1.1. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

A Python client for the Endpoint API, generated from the protos with a thin hand-written layer on top: session handling with Hello, Replay and reconnect, lease renewal, and the unary forms for endpoints that cannot hold a stream. Includes examples and notebooks that run against dev mode.

## Depends on

The protos. Integration tests need WP6.

## Acceptance criteria

Generated code comes from the tagged `api/` version and regenerates without manual edits; the session layer survives a server restart by replaying its installed paths; leases renew automatically and are released on exit; examples request a path in dev mode and print its carriers; unit tests run without a server; integration tests run in CI against the WP6 agent.
