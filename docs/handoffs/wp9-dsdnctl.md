# WP9 handoff: dsdnctl

Branch `wp9-dsdnctl`. No proto changed, no dependency added. The quickstart you asked for follows this package; see "For your review".

## What was built

`internal/ctl` (all the logic, testable) and `cmd/dsdnctl` (a few lines):

| Command | What it does |
| --- | --- |
| `topology show [nodes\|links\|prefixes] [--layer L]` | Reads a snapshot from the platform. No argument: the sequence and a count per element kind. An element in several layers is counted once. A link with no measured delay shows `-`, never `0us` |
| `attribute list`, `register NAME --type --applies-to ...`, `set ELEMENT NAME VALUE` | `set` looks up the attribute's registered type, so you type a plain value (`eu`, `0.25`, `FRA,DEU`) and cannot send the wrong type. It says when a value is pending (a mistyped element key stays pending) |
| `profile list`, `get`, `create NAME [flags]`, `create -f file.yaml`, `delete` | The file's unknown fields are rejected. The server's CEL warnings print |
| `path request DEST --profile P --source ADDR [--bandwidth N]` | Asks a WAN TE agent as an endpoint would and prints the instruction. Programs nothing; exits non-zero when refused |

Common: `--platform`, `--agent`, `--allow-non-loopback`, `-o table|json`. Flags may come after the positional arguments, as in kubectl.

**Security properties kept:** the token comes only from `DSDN_CTL_TOKEN` (a flag is refused); a non-loopback address is refused before any connection unless `--allow-non-loopback`; the token is never printed.

## How the acceptance criteria are met

Brief, WP9: "`topology show`, `attribute` and `profile` commands, and `path request` in dev mode."

- Unit tests (`internal/ctl`, `-race`): the real operator service over an in-memory connection, fakes for topology and the WAN TE agent. They cover every command, JSON shape, typed values, flag order, the token and loopback rules, and that bad arguments never dial.
- Run against the real binaries on this Mac (Postgres and NATS in Docker, the 5-node dataset replayed): `topology show` gave 5 nodes, 20 links, 32 prefixes; both profiles were created; `path request` returned `fc00:1:5::` for low-delay and `fc00:0:3:5::` for avoid-r2, matching the lab; a path outside policy printed `OUT_OF_POLICY` and exited 1; a host token was refused on `profile list`.

## Decisions the brief did not specify

In `docs/open-questions.md` (four WP9 rows): flags and environment only, no kubectl-style contexts (your choice of the simpler option); `path request` lets the lease lapse; the declared capabilities; which HLD command groups are left out.

## Not built

Identity and policy commands, reservations and allocations, `dsdnctl wan-te` plugins, the debug flag, shell completion, a config file with contexts, `topology watch`. gRPC errors print as Go reports them (`rpc error: code = ...`), which is correct but not pretty.

## CI results

See the PR.

## For your review

- **The quickstart.** You suggested building deployment pieces first. I agree. The brief mentions container images and an umbrella chart but schedules neither, and the roadmap lists deployment "in small pieces". Proposed order: (1) a small package of container images plus a `docker compose` file (Postgres with AGE, NATS, platform, WAN TE agent, replay of a chosen dataset), then (2) `docs/quickstart.md` on top of it. Helm can follow later. Say if you want a different order.
- **7 and 22 nodes.** Without routers, both run by replay; with your own XRd lab the live path needs GoBMP, which I can document but not test.
