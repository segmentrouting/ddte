# Proposal: the Linux agent (WP7)

Status: decisions 1 to 3 agreed with the maintainer; the rest are mine and open to change. Scope: `cmd/ddte-agent-linux`, `internal/agentlinux`, and a small shared dev-mode credential (`internal/devauth`). Sources: the HLD (endpoint interaction model, host programming), the v0.1 brief (WP7), `api/proto/ddte/endpoint/v1alpha1`. The route file format borrows its ideas from [srctl](https://github.com/jalapeno/srctl)'s `PathRequest` examples (a named list of routes per table, with the outbound interface); no code is copied.

## What the agent is

The endpoint side of the pull model, for a Linux host. It opens a `Session` to a WAN TE agent, declares what the host can do, asks for the paths listed in its route file, and programs each answer as a seg6 encapsulation route through netlink. It renews leases, applies pushed replacements make-before-break, removes routes when a path is withdrawn or its lease lapses, and replays what it has installed when a session reconnects.

## Acceptance criteria (brief, WP7)

Declares capabilities, programs seg6 routes through netlink, renews leases, replays installed paths on reconnect, removes routes on release.

## Decisions

1. **The route file is the trigger** (agreed). A YAML file lists the routes the host wants: a name, a destination (`address`, `prefix` or `service`), a profile, an optional `bandwidth-bps`, an optional `source`, and the outbound `interface` and routing `table`. The agent keeps each one installed. A local request API is not built.
2. **Flush on start, remove at lease expiry** (agreed). Routes carry a DDTE netlink protocol number (default 201, configurable). On start the agent deletes every route with that protocol in the tables it manages and requests again from the route file. A route is removed when its lease lapses unrenewed, so the host falls back to natural routing. Replay covers a dropped session inside one agent process. Fail-closed profiles (drop instead of falling back) are not built.
3. **Tests** (agreed). All logic is tested in `make test` against a fake kernel and a fake Endpoint server. A Linux-only test creates a network namespace as root and reads the seg6 routes back through netlink; CI runs it in the `integration` job under `sudo`. Packet capture is WP8.
4. **One route per destination prefix, installed with `RouteReplace`.** The kernel replaces a route atomically, so a pushed REPLACE for the same prefix never leaves a gap. The old lease is released after the replacement is in.
5. **Encapsulation modes.** `H.Encaps` is seg6 mode `encap`; `H.Encaps.Red` is `encap.red` (kernel 5.7 or later). The agent declares both, reduced first, so the WAN TE agent picks reduced and a single carrier needs no SRH. The L2 flavors are not declared. The agent builds the segment list from `Srv6Instruction.segments` and does not use the `srh` bytes, because netlink takes a segment list and the kernel writes the header; it checks that `outer_destination` equals the first segment.
6. **Guards on what the server returns.** The route's prefix must cover the requested address (for an `address`), lie inside the requested prefix (for a `prefix`), and for a service name it must not be a default route. A prefix that covers the address of the agent the host is talking to is refused, since it would cut the session. Anything else the agent cannot program (binding-SID instruction, more than one primary instruction, a flavor it did not declare, more segments than its declared depth, an IPv4 segment) is refused and its lease released.
7. **Agent list and reconnect.** `agents` is an ordered list; on a lost session the agent tries the next after a backoff, and sends a Replay of what it still holds.
8. **Dev mode only.** Plaintext gRPC with a static token from the environment (`DDTE_AGENT_LINUX_TOKEN`), refused toward a non-loopback address unless `allow-non-loopback` is set, with a startup warning. The token is never logged.
9. **Dependencies.** `vishvananda/netlink` and `vishvananda/netns` (both Apache-2.0, both named in the AGENTS tech stack). The netlink code is behind a `linux` build tag; other platforms build a stub that refuses to run.
