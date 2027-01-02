# Roadmap item 1a handoff: the Service Layer feed for TE agents

A TE agent can take its topology straight from IOS XR routers' Service Layer, with no platform, bus or database. Packages 0 to 4 and fail-static are merged, and the live check on the srv6-labs DDTE 7-node lab passed. Package 5, the fallback to the platform's feed, is roadmap item 28.

## What was built

| Package | What it added |
| --- | --- |
| 0, 0b | The topology epoch in the API: `TopologyVersion.epoch`, `PollUpdatesResponse.topology_epoch`, `PollUpdatesRequest.since_topology_epoch`, `Welcome.topology_epoch`, `InstalledPath.topology_epoch` (`api/CHANGELOG.md`) |
| 1 | `internal/topology/sources`: per-source mark and sweep, hold-downs, priorities between kinds, disagreement counts |
| 2a | The normalizer moved DDTE-side (`internal/topology/normalize`), with no change in the platform's output |
| 2b | `internal/topology/sldecode`: Service Layer messages to normalized changes, several routers as several sources; the lint rule that keeps Service Layer types at the edge |
| 3 | `internal/teagent/feed` and `TopologyBuilder`: the agent's feed interface, its own sequence, the epoch, readiness, `REASON_DRAINING` while not ready, an agent with no platform |
| 4 | `internal/teagent/slfeed`: one client per router, TLS, a login from the environment, keepalives, backoff, periodic resubscribe, hold-down, readiness after the first End; the dev-mode topology dump; `internal/topology/parity` and `lab/tools/topocompare`; `internal/slapi/slapitest` and `lab/tools/slfake`; Compose and Helm without the platform |
| Fail-static | When every source is lost and the last hold-down passes, the topology freezes (`sources.Config.KeepLast`, `feed.Freezer`) |

The decisions are rows in `docs/decisions.md` (topology and deployment sections, roadmap 1a). The proposal is archived as `docs/archive/proposals/service-layer-feed.md`.

## How to run it

**Compose.** `deploy/compose/compose.service-layer.yaml` is a separate file, with its own project name (`ddte-sl`), not a profile of `compose.yaml`: a profile cannot take the platform's services out of `docker compose up`. It starts the registry, its database and a TE agent with no `-platform`. Run `deploy/dev/gen-dev-config.sh` once for the policy and certificates, then:

```sh
export DDTE_SL_ROUTERS=r05=<r05 address>:57777,r06=<r06 address>:57777
export DDTE_TE_AGENT_SL_USERNAME=... DDTE_TE_AGENT_SL_PASSWORD=...
docker compose -f deploy/compose/compose.service-layer.yaml up --build -d
```

| Variable | Meaning |
| --- | --- |
| `DDTE_SL_ROUTERS` | required: `NAME=HOST:PORT`, comma-separated |
| `DDTE_TE_AGENT_SL_USERNAME`, `_PASSWORD` | the routers' login, from the environment of whoever runs Compose and in no file; `DDTE_TE_AGENT_SL_<NAME>_USERNAME` and `_PASSWORD` give one router its own |
| `DDTE_SL_CA_FILE` | a CA file on the host that verifies the routers (unset: the system roots) |
| `DDTE_SL_SKIP_VERIFY` | `true` accepts any router certificate (labs; the agent warns) |
| `DDTE_SL_INSECURE` | `true` is plaintext, for stand-ins on the Compose network, never with a login |
| `DDTE_SL_HOLD_DOWN` | how long a lost router's elements stay (default 30s) |

The profile `fake-routers` adds `lab/tools/slfake`, two stand-in routers that serve the 7-node capture's first dump; `deploy/compose/smoke-service-layer.sh` (in `make compose-smoke` and CI) uses it, creates the six quickstart intent templates and checks the six carriers.

**Helm.** `--set platform.enabled=false` with `serviceLayer.routers` (a list of `name` and `address`, optionally `domain` and `loginSecret`), `serviceLayer.login.existingSecret` and `serviceLayer.tls.caSecret`. `deploy/helm/check-service-layer.sh` renders and checks it.

**The lab.** The live check ran the agent from the Compose file above with an override file kept outside the repository, as the quickstart's: it attaches `te-agent` to the lab's `mgmt7` network so the routers' management addresses are reachable, and it turns the dump on with `-topology-dump PATH`, which needs `-dev` (the dump is refused otherwise). The override file is not in the repository; the quickstart's option 2 is to be rewritten around this stack.

**The dump.** With `-dev -topology-dump PATH`, `SIGUSR1` writes the agent's graph, feed status and per-router state to PATH, owner-only. Compare it with the platform's:

```sh
kill -USR1 $(pgrep -f 'ddte-te-agent.*-topology-dump')
bin/ddtectl topology show -o json > platform.json
go run ./lab/tools/topocompare agent-dump.json platform.json
```

## The live check (srv6-labs DDTE 7-node lab, main at de065ed)

- `topocompare`, the agent's Service Layer topology against the platform's (GoBMP): 185 elements agree and none differ (7 nodes, 40 links, 79 advertisements, 59 prefixes).
- The six templates, served with no platform: plain `fc00:0:7::`, low-delay `fc00:0:3:7::`, flex-128 `fc00:1:7::`, avoid-r05 `fc00:0:2:7::`, flex-129 `fc00:2:7::`, avoid-r06 `fc00:0:4:7::`.
- r03-r04 down then up: h1 moved to `fc00:0:7::` and back, with exactly one "path installed" per change.
- Service Layer server removed on r05: r05 lost, its hold-down passed, its elements removed, h1 unchanged.
- Removed on r06 as well: when r06's hold-down passed, the topology emptied and h1's route was withdrawn. This is the finding fail-static fixes (`docs/decisions.md`).
- Both servers restored: "a router is back" for each, h1's route returned with one install, and the Linux agent needed no restart. Reconnect backoff caps at 60 s and is left as it is.

## Known limits

- **Keepalive.** The default is 5 minutes with a 20 s timeout, because a router may close connections whose client pings more often than its policy allows. A silent connection is found within about 5 minutes 20 s; `--sl-keepalive` lowers it.
- **Replacements per change.** Live, one per change. Replayed back to back from a recording, about a quarter of the runs gave two updates for a link going down, because the feed applies a burst of records in more than one batch and the agent sends the same replacement again; the link coming back gave one. The "4 for it coming back" that this note first recorded was a window that also held prefix and SID events. Item 24's proposal has the measurements and the fix (a settle time before a batch is applied).
- **TLS settings are global** to all routers; only the login can be per router.
- **Metrics** are in-process values carried by the dump (per router: state, time since the last End, messages, elements, sweep removals; per feed: disagreements, `Frozen`, `FrozenSeconds`; per agent: the active feed and the sequence). Item 13 exports them.
- **Fail-static has no time limit**, and the platform's feed has no frozen state: if the platform is lost and stays lost, its feed retries forever, keeps the last graph, stays ready and says nothing (item 28's open questions).
- **The dump is dev mode only.**
- **Compose and Helm** run the agent fed by the routers you name; nothing here selects between a Service Layer feed and the platform's at run time (item 28).
- **The quickstart** still describes the platform's stack; option 2 is to be rewritten around this one.
