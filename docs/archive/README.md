# Archive

Notes from finished milestones, kept for history and for the few places that still point at them. Nothing here describes how DDTE works today; the HLD, the component designs in `docs/design/` and the code do.

- `proposals/`: proposals for finished work and design notes for work already built: the boundary lint rule, the v1.0 endpoint and registry API, GoBMP over mutual TLS, topology recovery for the BMP feed, the topology feeds proposal (now in the topology design), and the v0.1 design notes for the TE agent (WP6), the Linux agent (WP7) and the Service Layer collector (WP3b part 1). `docs/roadmap.md` links to them from its rows.
- `v0.1-handoffs/`: the handoff each v0.1 work package (WP0 to WP9) wrote when it ended: what was built, what the work found, what was left. `docs/decisions.md` links to three of them for detail: `wp2.md` (the generator schema and the TE scenario encoding rules), `wp3a.md` (the topology element keys) and `wp5.md` (the policy file schema).

The live lab result of v0.1 is not archived: it is `docs/handoffs/v0.1.md`. When a milestone ships, move its handoffs here and keep in `docs/handoffs/` only the ones still in use, such as a live lab checklist.
