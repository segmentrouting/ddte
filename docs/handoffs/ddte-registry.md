# Roadmap item 20 handoff: ddte-registry

`ddte-registry` is DDTE's one central service: the bandwidth registry, the group registry, intent templates and the color map, and the basic policy, in its own Postgres database, with no platform process and no NATS. Packages 0 to 7 are merged. This note says what each built, where the decisions are, and what items 21 and 22 take over.

## What each package built

| Package | What it added |
| --- | --- |
| 0 | API additions: `PolicyService.WatchPolicy`, `WatchPreemptionsResponse.reason` (`api/CHANGELOG.md`) |
| 1 | `cmd/ddte-registry`, its configuration (`DDTE_REGISTRY_*`), the dev-mode loopback listener, `internal/registry/store` with numbered migrations, health, graceful shutdown |
| 2 | `BandwidthService` Reserve, Resize, Move, Release and Confirm (`internal/registry/bandwidth`): all-or-none admission, priorities 0 to 7, preemption weakest and newest first, a Move that charges shared links once |
| 3 | `WatchAvailable` and `WatchPreemptions`, the expiry sweep, the capacity hold-down, event retention |
| 4 | `GroupService` and `RegistryViewService.ListAssociationGroups` (`internal/registry/group`): one atomic designation per association group, with a lease |
| 5 | `IntentTemplateService`, the color map and `WatchTemplates` (`internal/registry/templates`), moved out of the platform; the TE agent takes templates and colors from the registry |
| 6 | The basic policy: `internal/policy` (the decision code, DDTE's), the registry's `WatchPolicy` and role table, mTLS on the registry and on the agent's Endpoint API, and the agent deciding from its own copy (`internal/teagent/policy.go`) |
| 7 | `internal/registry/client` and its fake; the registry on its own plain Postgres in Compose and Helm; `lab/tools/registrysmoke`; the CI job "registry (postgres)"; the last template comments removed from the platform |

Per-package notes are in `registry-bandwidth.md`, `registry-streams.md`, `registry-groups.md` and `registry-templates.md` in `docs/archive/handoffs/`. Package 6 has no handoff of its own: its decisions are rows in `docs/decisions.md`, and `CHANGELOG.md` describes both its parts.

## The client (package 7)

`internal/registry/client` is what the TE agent imports in item 21; the agent never imports the server.

- **One interface**, `client.Registry`: Reserve, Resize, Move, Release, Confirm, Designate, Renew, GetDesignation, and the two watches. `*client.Client` implements it over gRPC and `fake.Registry` in memory. Unary calls return gRPC errors unchanged and a lack of bandwidth is a `Refusal` in the response, as the API has it.
- **Connecting.** `client.New` takes a connection the caller dialed. `client.Dial` takes the registry address and either the `internal/mtls` files or a dev-mode token, which it refuses for a non-loopback address. Nothing it logs or returns carries a token, a key or a certificate.
- **The streams reconnect.** `WatchAvailable` and `WatchPreemptions` open the stream again after a loss, with a backoff that doubles from 1s to 30s and starts over once a stream is live. A reopened stream starts with a fresh snapshot (the server's rule). `onLive` is called each time a subscription goes live and before its first message, with a nil cause the first time and the error that ended the previous stream after: this is the reconnect report. Notices are not replayed, so a caller `Confirm`s every reservation it holds from `onLive` after a reconnect and treats the ones reported missing as released (`docs/design/registry.md`, Availability).
- **Live means headers.** The server now sends the response headers as soon as a subscription exists, in both watches. Without them a client cannot tell that a quiet `WatchPreemptions` stream is subscribed, and a `Confirm` made before the subscription could miss a release in between. A stream the server refuses ends with trailers only; the client treats that as not live and reads the status.
- **The fake** keeps the server's rules for what an agent depends on: all or none across links, a refusal that names links and what they have available, preemption by priority with notice, Move charging shared links once, designation. It fails on command (`FailNext`, `SetDown`) and drops its streams on command (`Disconnect`). It has no time: no `end_time`, no designation lease expiry. It does not import the server, so code that uses it does not compile the server in.
- **Contract tests** (`contract_test.go`): one table of 13 behaviors, run against the fake (`TestContractFake`, no database) and against the real registry over Postgres (`TestContractRegistry`, `-tags integration`).

## Decisions

The decisions of the item are in `docs/decisions.md`, under ddte-registry, in the rows dated 2026-12-24 to 2026-12-30, including the ones from this package. The ones a reader of the code will meet first: priority ties preempt the newest; `end_time` is honored and `start_time` is not; the registry reads no topology and keeps the latest reported capacity per link; a capacity cut preempts only after a hold-down; policy is distributed, not asked about per request; mTLS by default and a static token in dev mode only; templates with no platform accept built-in attributes only; counters are plain in-process values until item 13.

## What is left for items 21 and 22

Item 21 (v1.0 features) uses the client:

- **Reserve, Resize, Move and Release from the agent's path code**, with the reservation's owner taken from the headend, color and endpoint (or the path class). The agent's reconnect rule is the client's `onLive`: `Confirm` what it holds and request the missing ones again.
- **Reporting capacity.** The agent sends each link's reservable capacity from its own feed in the requests it makes; nothing reports capacity without a reservation.
- **Colors.** The registry stores and distributes the color map and the agent receives it; resolving a color to a template for a request is item 21.
- **Association groups.** The agent calls Designate, renews at the interval Designate returns, and relays members to the designated agent over `ddte.agentinternal.v1alpha1`. The registry only designates.
- **Applying `WatchAvailable`** to the agent's graph for its own admission checks.
- `TemplateSync` and `PolicySync` in `internal/teagent` have their own reconnect loops with the same shape as the client's `Watch`. They could share it; that was left alone so package 7 changed no agent code.

Item 22 (high availability) takes over:

- **A synchronous standby and failover.** The registry runs one active instance on one database. Compose and Helm run a single Postgres with no standby, and nothing yet says how a standby takes over.
- **Durable stream versions.** `WatchAvailable` and `WatchTemplates` versions order messages within one registry process only. After a failover a client's first message is a snapshot, which replaces its view.
- **The policy's maximum age** (`docs/open-questions.md`): an agent keeps the last policy it received for as long as it runs.
- **Partitioning by region** and **scheduled reservations** (`start_time`) are not built.

Item 13 takes the deployment split into charts and the export of the counters (OpenTelemetry), which are plain in-process values today.

## Tests

- Unit and integration tests in each package, table-driven against Postgres; `make test-integration` runs them. The CI job "registry (postgres)" runs the registry's and the client's integration tests against plain Postgres only, with no NATS and no platform.
- The registry starts, migrates and serves with no platform process and no NATS: see the pull request for the test.
- `make compose-smoke` runs `lab/tools/registrysmoke` with the agent certificate: link capacities, a reservation that fits, one that is refused and holds nothing, a preemption that tells the holder, and a release.
