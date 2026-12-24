# Proposal: ddte-registry

Status: plan, for review (the API it serves is merged, sub-project 19). Roadmap sub-project 20; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

`ddte-registry` (`cmd/ddte-registry/`), DDTE's one central service, in the design of `docs/design/registry.md`. It holds, in its own Postgres database, the small durable state TE agents share, and nothing else: the bandwidth registry, the group registry, intent templates and the color map, and a basic policy.

- **Bandwidth registry.** Tracks reservable bandwidth per link and priority and grants reservations atomically across every link of a path in one database transaction, with priorities 0 to 7 and preemption with notice, atomic resize, make-before-break moves that do not charge shared links twice, scheduled reservations, admit-only requests, and optional partitioning with a synchronous standby. It admits against each link's reservable capacity, not measured utilization, so it needs no telemetry database. Where it learns each link's reservable capacity is an open question in `docs/design/registry.md`; this sub-project references it and does not decide it.
- **Group registry.** Designates one TE agent per association group, the first agent to ask when none is designated, and relays other agents' requests to it.
- **Intent templates and the color map.** Serves them to every TE agent. The intent template service that today sits in `ddte-platform` (`internal/operator`) moves here.
- **Basic policy.** Maps identities from mTLS certificates to the intent templates they may use and to their trust tier, from a policy file.

It runs without the platform.

## What exists today

- **The API** (`api/`, sub-project 19): `ddte.registry.v1alpha1` (`BandwidthService`, `GroupService`, `RegistryViewService`, `IntentTemplateService` with the color map and `WatchTemplates`) and the internal `ddte.agentinternal.v1alpha1` relay service. Nothing serves them yet.
- **Intent templates** are served by the platform, in memory, from `internal/operator` (`Store` and `Service`, with CEL checking against the attribute registry through `pkg/constraints`). The TE agent polls them every 30 seconds (`internal/teagent/registry.go`) from the same endpoint as the attribute registry, and is not ready until it has both.
- **The basic policy** is `internal/identity`: a policy file of principals (tokens hashed, tenant, tier, allowed intent templates and prefixes), the `IdentityService` that answers `Authenticate` and `Authorize`, and the interceptor. The platform runs it today; the TE agent calls it.
- **Postgres patterns** to follow are in `internal/topology/store`: embedded numbered migrations under an exclusive lock, one schema per test, `DDTE_TEST_POSTGRES_DSN`.
- **The boundary**: `internal/registry/` and `cmd/ddte-registry/` are already on the lint rule's DDTE list, so the registry cannot import `internal/operator` or `internal/identity` (both platform or mixed). What it needs from them moves or is rewritten.

## Layout

- `cmd/ddte-registry/`: the binary and its flags, environment and config file, in that order of precedence (`internal/config`).
- `internal/registry/store/`: the database, migrations and transaction helpers.
- `internal/registry/bandwidth/`, `group/`, `templates/`, `policy/`: one package per part, each with its own tests.
- `internal/registry/server/`: the gRPC services over those packages, and the interceptor.
- `internal/registry/client/`: a small client the TE agent uses (sub-project 21 calls it) and a fake for tests, so the agent never imports the server.

The registry has no NATS and no topology feed. Its streams (`WatchAvailable`, `WatchPreemptions`, `WatchTemplates`) are served from the database through an in-process notifier. One active instance serves, with a synchronous Postgres standby; how a standby takes over is `proposals/high-availability.md`, not this sub-project.

## Work packages

Each is one pull request, in this order. A later package may start when the ones it depends on are merged.

1. **Skeleton and store.** `cmd/ddte-registry`, config, the dev-mode listener (loopback, static token, startup warning, as `internal/devauth` does), `internal/registry/store` with migration 001 (empty tables for reservations, links, groups, templates, colors), health, graceful shutdown, a Postgres test harness, and the Dockerfile. It starts, migrates and serves nothing else. *Tests:* migrations apply twice and on a newer database refuse; two instances starting together migrate once.
2. **Bandwidth core.** `Reserve`, `Resize`, `Move`, `Release`, `Confirm` and the capacity bookkeeping, with no streams. Tables: `links` (link key, latest reported capacity, when and by whom it last changed) and `reservations` (owner, setup and hold priority, per-link amounts, revision, last agent). A request locks its links in key order, so two requests cannot deadlock, checks every link, and commits all or none. A request with setup priority *s* may preempt held reservations with a hold priority numerically larger than *s*; it takes the weakest first. `Move` charges links shared by the old and new path once. A link with no reported capacity is refused, never treated as unlimited or as zero. A reported capacity change is counted as a metric. Every input is validated: priorities 0 to 7, hold never weaker than setup, link keys non-empty, a bounded link count and amount, `start_time` other than unset answers `REASON_UNIMPLEMENTED`. *Tests:* table-driven against Postgres for each acceptance behavior; a concurrency test with `-race` where many requests contend for few links and the sum held never exceeds a link's capacity; a test that a preempted reservation is gone and named; an injected clock, no sleeps.
3. **Availability and preemption streams.** `WatchAvailable` (snapshot, then changes, with a version) and `WatchPreemptions`, fed by the transaction that changes a link. The agent that holds a preempted reservation is told with the preempting priority and the links. *Tests:* a watcher sees every change in order; a slow watcher is dropped, not allowed to stall a commit; a reconnecting watcher gets a fresh snapshot.
4. **Group registry.** `Designate`, `Renew`, `GetDesignation` and the operator view. Designation is one atomic insert-or-take-over on the group key: the first asker wins, a designation whose renewal lapsed can be taken, and two agents asking at once get the same answer. The key includes the tenant the agent asserts. *Tests:* concurrent `Designate` calls agree; a lapsed designation is taken over by the next asker; `Renew` after a takeover reports it was lost.
5. **Intent templates and the color map.** Move `IntentTemplateService` out of `internal/operator` into `internal/registry/templates`, store it in Postgres, add the color RPCs and `WatchTemplates`. A color entry must be non-zero and name an existing template, and a template that a color uses cannot be deleted. The platform stops serving the service, `ddtectl` reaches it at the registry's address, and the TE agent takes templates and colors from `WatchTemplates` instead of the poll. The agent keeps polling the platform's attribute registry only when a platform is configured, and is ready without one (see the questions below). *Tests:* the existing template tests move with the code; colors; a watcher sees a change; an agent with no platform becomes ready.
6. **Basic policy and the registry's own authentication.** The registry serves `ddte.identity.v1alpha1.IdentityService` from the policy file, so a TE agent with no platform authenticates its endpoints against the registry. The policy file, principal and interceptor code that `internal/identity` holds moves to `internal/registry/policy` (or a shared package, if the platform keeps using it unchanged). The registry's own methods need an agent role (bandwidth, group, `WatchTemplates`, the identity service) or an operator role (templates and colors, the views); a caller with neither is refused with `OUT_OF_POLICY`. mTLS is the default; dev mode is the static token. *Tests:* each method refused for the wrong role and for no credential; the log holds no token.
7. **Client, deploy and the platform clean-up.** `internal/registry/client` and its fake; Compose and Helm for the registry with its own Postgres (not the AGE image, since the registry needs no graph); a Compose smoke that reserves and refuses; a CI job for the registry's integration tests; the platform's copy of the intent template code deleted; the handoff. *Tests:* the Compose smoke; the registry starts and serves with no platform process.

Sub-project 21 uses the client to make the TE agent reserve, relay and apply colors; none of that is in this sub-project.

## Security

Every input is validated at the boundary (priorities, hold never weaker than setup, key and name lengths, link and template counts, amounts). The registry trusts the calling agent's certificate identity, takes the reservation owner from the request, and logs which agent made each change; it never logs a token or a whole certificate. The tenant in a group key is asserted by the agent from the endpoint's verified identity. Dev mode binds to loopback and warns at startup. Policy files hold token hashes only.

## Open implementation questions

Added to `docs/open-questions.md`:

- Which attributes may an intent template name when there is no platform. The registry checks CEL against the attribute registry today, and that registry is the platform's.
- Whether v1.0 honors `end_time` (expire a reservation) or, like `start_time`, answers `REASON_UNIMPLEMENTED`.
- How the weakest-first preemption breaks ties between reservations of equal hold priority.

One design question for the design documents, which the plan assumes the answer to: the registry serves the `IdentityService` and hosts the basic policy, since DDTE needs it with no platform, and the platform's identity providers extend it later.

## Depends on

Sub-project 19 (the API proposal and its `api/` change, first); the boundary lint rule (26), so the registry never imports a platform package.

## Acceptance criteria

A reservation succeeds on every link of its path or fails on all of them; a refusal names the links and their available bandwidth; a lower-priority reservation is preempted with notice; a resize is atomic; two agents asking for the same association group are given the same designated TE agent; every agent applies the same intent template for a color; the registry starts and serves with no platform process; every behavior has table-driven tests against Postgres in CI.
