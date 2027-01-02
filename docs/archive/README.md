# Archive

Notes from finished work, kept for history and for the few places that still point at them. Nothing here describes how DDTE works today; the HLD, the component designs in `docs/design/` and the code do.

- `briefs/`: `v0.1.md`, the implementation brief for v0.1: its exit criteria, inputs, work packages and the first statement of the encoding rules, now in the DDTE HLD. Later work is planned as roadmap items, each with a proposal, and has no brief.
- `proposals/`: proposals for finished work and design notes for work already built: the boundary lint rule, the v1.0 endpoint and registry API, GoBMP over mutual TLS, topology recovery for the BMP feed, the topology feeds proposal (now in the topology design), the Service Layer feed proposal (item 1a), and the v0.1 design notes for the TE agent (WP6), the Linux agent (WP7) and the Service Layer collector (WP3b part 1). `docs/roadmap.md` links to them from its rows.
- `handoffs/`: handoffs of finished roadmap items that nothing current needs: item 19's API change (`api-v1.md`), item 23's GoBMP connection over mutual TLS (`gobmp-nats-mtls.md`), and the per-package notes of item 20 (`registry-bandwidth.md`, `registry-streams.md`, `registry-groups.md`, `registry-templates.md`). Item 20's own handoff stays in `docs/handoffs/ddte-registry.md`, because items 21 and 22 build on it.
- `v0.1-handoffs/`: the handoff each v0.1 work package (WP0 to WP9) wrote when it ended: what was built, what the work found, what was left. `docs/decisions.md` links to three of them for detail: `wp2.md` (the generator schema and the TE scenario encoding rules), `wp3a.md` (the topology element keys) and `wp5.md` (the policy file schema).

The live lab result of v0.1 is not archived: it is `docs/handoffs/v0.1.md`. When a milestone ships, move its handoffs here and keep in `docs/handoffs/` only the ones still in use, such as a live lab checklist.

## Completed roadmap items

| # | Item | Release | Result |
| --- | --- | --- | --- |
| 1a | [Service Layer feed for TE agents](proposals/service-layer-feed.md) | v1.0 | A TE agent takes its topology from IOS XR routers' Service Layer with no platform, and keeps it frozen when every router is lost; the live check on the 7-node XRd lab passed. Package 5 became item 28. Handoff: `docs/handoffs/service-layer-feed.md` |
| 1c | Direct mode for app agents | Retired | Agent feeds became the only mode; the feed interface is part of item 1a. Proposal: [topology feeds](proposals/topology-feeds.md) |
| 17 | [Topology recovery for the platform's BMP feed](proposals/topology-recovery.md) | v1.0 | The platform creates the `goBMP` stream with limits retention, and the adapter handles a BMP peer-down. One question, restarting after a quiet period, is open in `docs/open-questions.md` |
| 19 | [v1.0 endpoint and registry API](proposals/endpoint-registry-api.md) | v1.0 | The `api/` change is merged (`handoffs/api-v1.md`) |
| 20 | [ddte-registry](proposals/ddte-registry.md) | v1.0 | `ddte-registry` serves the bandwidth and group registries, intent templates and the color map, and the basic policy from its own Postgres database, with a client and a fake for the TE agent. Handoff: `docs/handoffs/ddte-registry.md` |
| 23 | [GoBMP connection to NATS over mutual TLS](proposals/gobmp-nats-security.md) | v1.0 | GoBMP uses mutual TLS with its own certificate, limited to `gobmp.>`; the live lab re-run passed (`handoffs/gobmp-nats-mtls.md`) |
| 26 | [DDTE and platform boundary lint rule](proposals/boundary-lint.md) | Now | The depguard rule in `.golangci.yml`, and the check on proto imports |
