# Proposal: A read-only topology view on the TE agent

Status: plan in review. Roadmap item 29; target release: v1.0. `docs/roadmap.md` tracks it; this file is its plan.

## Scope

An operator can read the topology a TE agent holds, and the state of its feed, with no platform deployed. Today a TE agent on the Service Layer feed shows its topology only through the dev-mode dump (`--dev --topology-dump`, written on `SIGUSR1`), which is a debugging aid, not an operator interface. `ddtectl topology show` reads the platform, so in a deployment with no platform (the v1.0 target, and quickstart option 2) the operator has no supported way to see what DDTE computes against.

- **The topology.** The TE agent serves the platform's read API, `ddte.topology.v1alpha1.TopologyService` `GetSnapshot`, on its existing mTLS listener, from its own graph. Serving the same service and messages means `ddtectl topology show` and its `nodes`, `links`, `prefixes` and `-o json` views work against either, with no second renderer.
- **The feed's state.** A small read-only status call: the active feed, ready or not and why, frozen and since when, the sequence, and per Service Layer router its state, the time since its last `End`, and its counters. This is what the dump's header carries today. The epoch stays out: it is for the clients the agent answers. `ddtectl agent status` shows it.
- **Who may call it.** Operator certificates only: the principals the policy marks `operator: true`, as the registry does for intent templates. Endpoint certificates are refused, as the 2026-12-14 decision requires ("the Endpoint API must never expose topology"). In dev mode the same rule holds.
- **`ddtectl`.** An explicit way to point `topology show` at a TE agent instead of the platform, and `agent status`, using the operator certificate.
- **The dump.** It stays, in dev mode only, for debugging. The quickstart's option 2 moves from the dump to `ddtectl topology show` against the TE agent.

Out of scope: writes of any kind (operator attributes stay with the platform), `WatchChanges` (decision 3), and metrics export, which is item 13.

## Depends on

Item 1a (done): the TE agent's graph, the feed status the dump already serializes, and the policy's operator principals. Related: item 2 (GUI) would build on this view and would need `WatchChanges`; item 13 (deployment and observability) exports the same counters as metrics; item 27 (the platform's own repository) affects where the served service is defined (decision 1).

## What exists, and what it means for the plan

- The agent authenticates every call in `internal/teagent/auth.go`. It resolves the certificate (or, in dev mode on a plaintext connection, the token) against the policy it holds, refuses the TE agent role, and puts the principal in the context. It keeps the policy's `Operator` flag to itself: nothing downstream sees it.
- `internal/identity.Interceptor` has the `OperatorOnly` prefix list the platform uses, but `internal/identity` is the platform's and the lint rule `ddte-never-imports-the-platform` keeps the agent from importing it. The registry has its own table (`internal/registry/auth.go`) over the same `internal/policy` caller. The agent gets the same, in its own authenticator.
- `internal/topology/service.Service.GetSnapshot` is the platform's and reads a Postgres store. `internal/topology/service` is platform code, so the agent cannot import it either.
- `pkg/graph.Graph` holds the IGP nodes and links and the prefixes and advertisements, as the messages the feed delivered. It does not keep an element's `layers`, and it drops BGP nodes and BGP peering links when it loads. Its `Elements()` returns a copy sorted node, link, prefix, advertisement; the store orders by kind name, then key. `Sequence()` and `Elements()` are two locked reads, so a caller can get a sequence that does not belong to the elements.
- The existing TE agent status is `teagent.Status`: feed, ready, frozen (a reason string that includes the time), epoch, sequence and the Service Layer feed's status.
- `ddtectl topology show` always reads the platform, with the token. It prints what it receives; its `-o json` lists elements in the order they arrive.
- `lab/tools/topocompare` already reads either the dump or `ddtectl topology show -o json` for each of its two inputs.

## Decisions

### 1. Where the code lives

**The serving logic is shared, over a one-method interface; the elements are each side's own.** The two implementations must return the same elements for the same input, and the parts that can drift are small and are not the data: the validation of the request, the meaning of a layer filter, the chunking and framing of the response, the order of the elements, and the mapping of errors. They go in a new DDTE-side package, `internal/topology/snapshot`:

- `Source` is the method the platform's store already has: `Snapshot(ctx, layers, chunkSize, fn(sequence, elements, last))`. The platform's `Store` keeps satisfying it, so `service.Service.GetSnapshot` becomes a call to `snapshot.Serve` and its tests do not change. The agent's source reads its graph.
- `Serve` validates the layers (the platform's rule: an unspecified or unknown layer is `INVALID_ARGUMENT`), asks the source, and sends the chunks. `InLayers(element, layers)` is the one definition of a layer filter (no layers means all; otherwise any layer in common), used by the agent's source and by the platform's fake store. The store's SQL says the same thing (`layers && $1`), and the integration test in package 2 checks the two agree.
- The canonical order is the store's: by kind name, then key. The agent's source sorts to it, so `-o json`, which prints in arrival order, is the same from both.

The new package is DDTE-side: it is added to the DDTE list in `AGENTS.md` and to the allow-list of the `ddte-never-imports-the-platform` rule in `.golangci.yml`, and the platform imports it, which the boundary allows.

**Layers.** The graph does not keep `layers`, so the agent derives them. The normalizer's rule (MT 0 is IPv4, MT 2 IPv6, each also in its composite layer; a prefix and its advertisement in the composite layer of their address family) becomes one exported function, `normalize.ElementLayers`, which the normalizer itself uses when it builds an element, so there is one definition. A test runs it over every element the normalizer produces from `srv6-labs-22`'s GoBMP dataset and the 7-node capture and requires it to equal the `layers` the normalizer set: a change to the rule that only one side follows fails there.

**Layers have never been compared.** The live check of item 1a compared dumps that carried no `layers`, and `internal/topology/parity` (the decoder's parity test and `topocompare`) compares keys and the fields path computation reads, not layers. Package 2 closes that: the decoder's parity test (`TestParityWithGoBMP`) also requires, for every element, that the `layers` the Service Layer path gives equal the `layers` the GoBMP path gives and both equal `normalize.ElementLayers` of the element; the same test runs for the 7-node capture against itself through the agent's graph. Where the two paths disagree, the item stops and reports it, because a layer filter would then return different elements from the two. The alternative, keeping `layers` in the graph, touches every apply path of a public package and costs memory for nothing the agent computes with, and is not recommended.

**An atomic read.** `Graph` gains `Snapshot() (sequence, elements)` under one read lock, so a served snapshot's sequence is the one its elements belong to. The dump uses it too.

**What the agent never has.** BGP nodes and BGP peering links. A request for a composite layer returns the IGP elements, its prefixes and its advertisements, and the summary line of `ddtectl topology show` has no BGP rows. An agent fed by the Service Layer never has them, since the Service Layer carries no BGP sessions; an agent fed by the platform has dropped them when it loaded.

**Proof that the two answer alike.** One conformance test in `internal/topology/snapshot`, with a table of requests (no layers; each of the four layers; two layers; an unknown layer; an unspecified layer; a chunk size smaller than the number of elements), runs against both sources loaded with the same elements, and compares the full ordered responses (sequence, elements with their layers as `normalize.ElementLayers` derives them, `last`), and a second table loads the Service Layer path's elements into one source and the GoBMP path's elements of the same network (`srv6-labs-22`'s same-hour pair) into the other and compares the layers and the elements each layer request returns. The elements are the IGP elements the normalizer produces from the GoBMP datasets (which the platform's fake store holds with their layers as built) and from the 7-node capture. For the agent's side the elements go through the graph's `Load` as the feed does. Package 6 repeats the first end to end through `ddtectl`.

**A consequence for item 27.** `TopologyService` is the platform's service, and `ddte.topology` is the "mixed" proto package, which splits when the platform moves to its own repository. Until then the agent serving that service is within the rules, because the messages and the service are one Go package. At the split the service definition goes with the platform, and the agent would need its own read service with the same messages, in a DDTE package (a DDTE proto package cannot import a mixed one now, which is why the status service below cannot carry topology elements today). That is a change to `ddtectl`'s client and to the agent's registration, not to the renderer or the serving code. `internal/topology/snapshot` stays internal to this module: after the split the platform cannot import it, so the platform takes a copy of the package, with its conformance table, at the split, alongside its own read service; the copy is the platform's from then on, and its table keeps it honest against the same requests. Item 27's proposal has this line. No sentence in the HLDs or `docs/design/` needs to change for this item.

### 2. Semantics against the platform's `GetSnapshot`

- **Request.** The request has one field, `layers`. It is validated and filtered as the platform does (decision 1). There is no filter by kind.
- **Response.** A stream of chunks of at most 500 elements (the platform's default), each with the sequence, the last marked `last`. The sequence is the agent's own, the one its graph holds and the dump shows. It is comparable within one epoch of one agent only: it restarts at a restart and at a change of feed, and it is not the platform's sequence. The API's comment says so (package 1).
- **Not ready.** An agent that has no topology yet answers `UNAVAILABLE` with `REASON_DRAINING`, and its message says what it waits for (the builder's `Waiting`: the feed and what each router is doing), as the Endpoint API does before it is ready. The view is gated on the topology only: an agent still waiting for its templates or the policy serves the topology it has. (The authentication still needs the policy: with none held, every call is `UNAVAILABLE`, as now.)
- **Frozen.** A frozen agent serves the graph it holds, unchanged. It does not refuse, because the operator wants to see what is frozen, and `agent status` says it is frozen and since when. So that a table is not mistaken for a live one, `ddtectl topology show --from agent` also asks for the status and writes a line to standard error when the agent is frozen or not ready ("the TE agent's topology is frozen since ..."), and leaves standard output alone. The Endpoint API's refusal of new computations while frozen is unchanged.
- **Load.** Taking a snapshot copies the elements under the graph's read lock. At 185 elements it is nothing. At a large network it holds writers for the time of the copy, so the view limits concurrent `GetSnapshot` calls (four, a constant, `RESOURCE_EXHAUSTED` beyond it) so that an operator's loop cannot hold the agent's feed back.

### 3. `WatchChanges`: not in v1.0

`WatchChanges` is left out. The agent answers it with `UNIMPLEMENTED` (the embedded `UnimplementedTopologyServiceServer`), after the same operator check, and its message says to use `GetSnapshot`. What serving it would cost on the agent:

- **A change log.** The agent keeps none. The builder applies each batch and numbers it, and nothing is retained. A log is a bounded buffer of the changes applied (at roughly 1 KB an element, 10,000 changes are about 10 MB) and the rule for when it is cut: a snapshot load, a change of feed and a restart each begin a new log, so every watcher is sent `OUT_OF_RANGE`.
- **A replay window.** `from_sequence` below the log's start is `OUT_OF_RANGE`, as on the platform, and the window's length (by count or by age) has to be chosen and then tested against the settle of item 24, which changes how many changes a link flap makes.
- **Streams.** A wake-up for waiting watchers, a layer filter on changes, and a rule for a slow reader (dropped when its queue fills, as `Session` does).

The operator view in v1.0 needs none of it: `ddtectl topology show` reads a snapshot. The GUI (item 2) would need it, and this plan leaves the design to that item.

### 4. The status call

A new package in the `api/` module, **`ddte.agent.v1alpha1`**, with the service **`AgentStatusService`** and one method, `GetStatus`. It is a DDTE package (added to the DDTE list in `api/packages.yaml`) and imports nothing but the well-known types, which is why it does not reuse the topology messages. It is `v1alpha1`, so it may break until v1.0 and the changelog says when it does.

```
service AgentStatusService {
  // GetStatus is read-only and answers even before the agent is ready.
  rpc GetStatus(GetStatusRequest) returns (GetStatusResponse);
}
message GetStatusRequest {}
message GetStatusResponse {
  string feed = 1;                       // the active feed's name; empty for none
  bool ready = 2;                        // a topology is held and it is not frozen
  string not_ready_reason = 3;           // what the agent waits for; empty when ready
  bool frozen = 4;
  google.protobuf.Timestamp frozen_since = 5;   // set when frozen
  uint64 sequence = 6;                   // the graph's own, within one epoch
  repeated FeedSource sources = 7;       // the Service Layer routers; empty for other feeds
  FeedCounters counters = 8;
}
message FeedSource {
  string name = 1;                       // the router's name, as configured
  SourceState state = 2;                 // connecting, syncing, up, disconnected, authentication failed
  SourceHeld held = 3;                   // up, lost or expired: what the topology holds from it
  uint64 sessions = 4;
  uint64 messages = 5;
  uint64 entries = 6;                    // the elements in them
  uint64 sweep_removals = 7;
  google.protobuf.Duration since_end = 8;  // unset until its first End
}
message FeedCounters {
  uint64 changes = 1; uint64 disagreements = 2; uint64 swept = 3; uint64 expiries = 4;
  map<string, uint64> skipped = 5;       // entries left out, by topic and reason
}
```

The fields are the dump's header (`teagent.Status` and `slfeed.Status`). Disagreements, swept and expiries are counters of the whole feed (the tracker keeps them for all routers together), so they are in `FeedCounters` and not per router. What it does not carry: the epoch, any address of a router, any login or other secret (the router's name is all it says about a router), and no element of the topology. A test sets a login in the environment and requires that no field of a response, and no log line of the call, contains it. A feed with no routers (the platform's) has an empty `sources`, and the recorded feed of item 24 adds fields (a `Recording` block) with no change to these.

**`api/CHANGELOG.md`** (package 1, before any code uses it):

- *Added.* `ddte.agent.v1alpha1`: `AgentStatusService.GetStatus`, read-only, for operators. The package is on the DDTE side of the boundary.
- *Documented (no schema change).* `topology.TopologyService`: a TE agent also serves `GetSnapshot`, from its own graph, to operator principals only; its `sequence` is the agent's own and is comparable within one epoch of one agent; a TE agent holds only IGP elements, so it has no BGP nodes or peering links; `WatchChanges` on a TE agent is `UNIMPLEMENTED` in v1.0.

### 5. Authorization

The listener's two interceptors stay; the agent's `Authenticator` gains an operator rule and nothing else about the Endpoint API changes.

- **How it finds operators.** It already resolves the caller against the policy the agent holds, and `policy.Caller` carries `Operator` (from `operator: true`, matched by the certificate's SAN as for the registry). `authenticate` keeps the flag in the context with the principal.
- **The rule.** Methods under `/ddte.topology.v1alpha1.` and `/ddte.agent.v1alpha1.` need an operator principal, in the style of `identity.InterceptorOptions.OperatorOnly`, kept as a short list in `auth.go`. Any other principal, an endpoint's certificate included, gets `PERMISSION_DENIED`, and the response never says why. The check happens before the handler, so `WatchChanges` is denied to an endpoint before it is `UNIMPLEMENTED`. The TE agent role is refused as now.
- **Dev mode.** The same rule, with no exception. A plaintext listener in dev mode accepts a static token, resolved against the same policy: an operator's token reaches the view, an endpoint's token gets `PERMISSION_DENIED`. `ddtectl` sends the certificate and not a token to the agent for these calls (decision 6), so the token path is for other clients. A token sent over TLS is ignored, as now.
- **The Endpoint API.** It never calls the view, and a test registers both on one listener and requires that no method of `EndpointService` returns an element. The 2026-12-14 decision stands: the Endpoint API does not expose topology.
- **What is logged.** A denial is logged as any other refusal is, with the method and no credential.

### 6. `ddtectl`

- **An explicit choice, no guessing.** `ddtectl topology show` gains `--from platform|agent` and the environment variable `DDTE_CTL_FROM` (`platform` or `agent`). The flag overrides the variable, and the default is `platform`, which is today's behavior, so nothing that runs now changes. Nothing is guessed from any other variable: `DDTE_CTL_AGENT` is already set for `path request` in the Compose stack, and would say nothing about where to read topology. `--from agent` reads the address of `--agent` (`DDTE_CTL_AGENT`). `ddtectl agent status` has no choice to make and always reads `--agent`.
- **The certificate, not the token.** Both go over mTLS with the operator certificate (`--tls-ca`, `--tls-cert`, `--tls-key`). The certificate settings are the flags or the `DDTE_CTL_TLS_CA`, `DDTE_CTL_TLS_CERT` and `DDTE_CTL_TLS_KEY` variables, as for the registry (the flags override the variables), and "no certificate given" means none of either. With `--from agent` and no certificate, `ddtectl` stops before it dials: "reading the TE agent's topology needs an operator certificate: set --tls-ca, --tls-cert and --tls-key". The token is not used for the agent.
- **The renderer is unchanged.** `--from agent` calls the same `snapshot` and `showTopology` over a different connection; `nodes`, `links`, `prefixes`, `--layer` and `-o json` work as they do. `agent status` is new: a table (feed, ready, frozen and since when, sequence, then one row per router with state, held, time since `End`, messages, entries and sweep removals, then the counters), and `-o json` for the response.
- **The errors a user sees when pointed at the wrong target**, each a sentence that says what to do, and each a test:

  | Situation | What the user sees |
  | --- | --- |
  | `--from agent` with no certificate, flag or variable | the usage error above, before dialing |
  | `--from agent` at the platform's address | the TLS handshake fails; the message adds "is --agent the TE agent? the platform is --platform" |
  | `--from platform` at the agent's address | the connection is refused or the call is unauthenticated; the message adds "the TE agent serves topology to operator certificates: use --from agent" |
  | an endpoint's certificate | "the certificate is not an operator's: the policy must mark it `operator: true`" (from `PERMISSION_DENIED`) |
  | the agent has no topology yet | the agent's own message, naming what it waits for (from `UNAVAILABLE` with `REASON_DRAINING`) |
  | `agent status` at the platform, the registry or an older agent | "this address does not serve the agent status: is --agent the TE agent, at a version that has it?" (from `UNIMPLEMENTED`) |
  | `--from` or `DDTE_CTL_FROM` with another value | the usage error naming the two values |

- **`agent status` is not `topology`.** The help text, `usage` in `internal/ctl/ctl.go`, says so, and lists `--from`.

### 7. `topocompare`

**No change to take live targets.** `topocompare` already reads, for each input, either the dump or the array `ddtectl topology show -o json` prints, so the live check runs without the dump:

```sh
go run ./lab/tools/topocompare \
  <(bin/ddtectl topology show --from agent -o json) \
  <(bin/ddtectl topology show --from platform -o json)
```

A `topocompare` that dialed targets itself would repeat what `ddtectl` does (the certificate for the agent, the token for the platform, the errors above) and would be a second client to keep right. The handoff of item 1a and the quickstart show the command; that is the only edit (package 7).

## Packages

Small, in order; each has its tests and merges on its own.

1. **The API.** `ddte.agent.v1alpha1` in `api/proto/ddte/agent/v1alpha1/`, its line in `api/packages.yaml`, the generated code, the changelog entries of decision 4. `buf lint` and `buf breaking` pass; `make lint` runs `protodeps`. No Go code uses it yet.
2. **Shared serving, layers and the atomic read.** `internal/topology/snapshot` (`Source`, `Serve`, `InLayers`, the order), the platform's `GetSnapshot` rewritten over it, `normalize.ElementLayers` with its drift test, `Graph.Snapshot`, and the `AGENTS.md` and `.golangci.yml` lists. Tests: the conformance table over the platform's fake store and an agent source (decision 1); the platform's existing service tests unchanged; an integration test, in the existing Postgres job, that runs the same table against the real store, so the SQL filter and order agree with `InLayers` and the canonical order; the drift test; the layers comparison of the decoder's parity test; the atomic read under concurrent writes.
3. **Authorization.** The operator rule in `auth.go`. Tests, with `mtlstest` certificates: an operator's certificate is admitted to a method under each prefix; an endpoint's certificate and the TE agent role are refused (`PERMISSION_DENIED` for the first, as now for the second); in dev mode an operator's token is admitted and an endpoint's is refused, on a plaintext listener; a token over TLS is ignored; the Endpoint API methods are unchanged.
4. **The agent's view.** The `TopologyService` implementation (`GetSnapshot`, `WatchChanges` as `UNIMPLEMENTED`) and `AgentStatusService`, both registered on the existing listener behind the rule, `TopologyBuilder.Status` with a structured frozen time, the concurrency limit, the dump's header from the same status. Tests: the request table (layers, invalid layers, chunking); not ready gives `UNAVAILABLE` and `REASON_DRAINING` with what it waits for, and `GetStatus` answers then; frozen serves the held graph and `GetStatus` says frozen and since when; the sequence is the graph's; the limit; no login in any response or log line.
5. **`ddtectl`.** `--from`, `agent status`, the errors of decision 6, the frozen line on standard error, the help text. Tests with fake servers for each row of the table, for the flag overriding the variable, for the certificate counted from the variables alone, for the `-o json` and table output of `agent status`, and that `--from platform` behaves as before.
6. **The acceptance in CI.** The end-to-end test of the criteria below, in `internal/teagent` beside `slfeed_e2e_test.go`, and the `topocompare` pipeline check.
7. **Quickstart and handoff.** The change to option 2 below, and the `topocompare` command in the handoff of item 1a.

## Tests and CI

All unit tests, run by `make test` in the `lint, test, build` job (53 s today); the agent, feed and decoder tests together take about 2.5 s on a laptop, and the plan expects this item to add about 5 s, which package 6 reports measured. The one integration test, in package 2, runs in the existing `integration (postgres)` job (91 s) and adds a second or two. `api (buf, generated code)` runs for package 1. The Compose and Helm smoke tests do not change; the Compose `ctl` service already has the operator certificate and `DDTE_CTL_AGENT`.

## Acceptance criteria

In CI, with no platform, bus or database for the agent's side:

1. **The same topology as the platform's, for the same input.** An agent on the fake Service Layer server and the 7-node capture (`lab/datasets/ddte-7-node-xrd/slapi/`), read with `ctl.Run` and an operator certificate, gives `ddtectl topology show`, its `nodes`, `links` and `prefixes` views, with and without `--layer` for each layer, and `-o json`, byte for byte the output of the same commands against the platform's `service.Service` holding the same decoded elements. "The platform's result on the same network" is the platform's service on the elements the agent's decoder produced, because the platform has no Service Layer feed and the 7-node XRd lab has no GoBMP recording in the repository; the decoders' parity is a separate, existing test (`TestParityWithGoBMP`) and the live check of item 1a.
2. **`topocompare`** on `--from agent` and `--from platform` JSON of those two reports every element in agreement and none differing.
3. **`ddtectl agent status`** shows each router (`r05`, `r06`) with its state; after both routers are lost past the hold-down it shows the frozen state and its time, and `ddtectl topology show --from agent` still prints the held topology and the frozen line on standard error.
4. **An endpoint certificate is refused with `PERMISSION_DENIED`** on `GetSnapshot`, `WatchChanges` and `GetStatus`, on the mTLS listener; and an endpoint's token on a dev-mode plaintext listener the same.
5. **Quickstart option 2** uses `ddtectl` against the TE agent instead of the dump.

## The quickstart change that follows (package 7)

Option 2's "Count what it holds" step (`docs/quickstart.md`, the second step of "Run the TE agent") today says that `ddtectl topology show` reads the platform, and has the reader signal the agent, copy the dump out of the container and count elements with `jq`. It becomes:

```sh
export DDTE_CTL_TLS_CA=deploy/compose/certs/ca.pem DDTE_CTL_TLS_CERT=deploy/compose/certs/operator-client.pem DDTE_CTL_TLS_KEY=deploy/compose/certs/operator-client.key
export DDTE_CTL_FROM=agent
bin/ddtectl topology show
bin/ddtectl agent status
```

with the counts the summary of `topology show` prints (the expected 7 nodes, 40 links, 59 prefixes and 79 prefix advertisements, as now) in place of the `jq` counts, a sentence that `agent status` gives each router's state in place of the dump's `serviceLayer` section, and the paragraph about the extra prefixes kept. The `export` of the operator certificate moves up from the next step ("Create the intent templates, as the operator"), which then only refers back to it, and `DDTE_CTL_FROM=agent` is exported once beside it, so the later commands in the option read the agent with no flag (`ddtectl intent-template` and `path request` do not read it). The dump stays documented in one line for debugging, as dev mode only. Nothing else in the quickstart changes, and option 1, which runs the platform, is untouched.
