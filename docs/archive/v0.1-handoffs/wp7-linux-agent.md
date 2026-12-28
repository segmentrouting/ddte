# WP7 handoff: the Linux agent

Branch `wp7-linux-agent`, PR #31. The design is `docs/proposals/wp7-linux-agent.md`; the first three decisions in it were agreed before coding. No proto changed. WP8 (lab and end-to-end CI) waits for your review.

## What was built

`internal/agentlinux` and `cmd/dsdn-agent-linux` (dev mode only):

- **Session**: Hello (capabilities, version, name, source addresses), Welcome, then a Replay if the host holds paths, then a path request for every route in the route file that has no path. The agent list is ordered; a lost session moves to the next agent after the reconnect delay.
- **Capabilities declared**: Linux seg6 target, uN and uA, F3216, a configured SID depth (default 8), `H.Encaps.Red` then `H.Encaps`. No factored form or probes.
- **Route file**: YAML `routes:`, each with a name, one of `address`, `prefix` or `service`, a profile, and optional `bandwidth-bps`, `source`, `interface` and `table`. A file with any invalid route is refused whole.
- **Programming** (`Kernel` interface; netlink on Linux, a refusing stub elsewhere): one seg6 route per destination prefix, written with `RouteReplace` so a replacement never leaves a gap. Routes carry netlink protocol 201 (configurable).
- **Lifecycle**: renewal at the lease's interval with jitter; a pushed REPLACE installs the new route first, then releases the old lease; WITHDRAW removes the route, releases the lease and asks again after the retry interval; a lease that runs out unrenewed removes its route (also while no agent is reachable); on start the agent deletes every route it owns in the tables it manages; on a clean stop it deletes what it installed.
- **Checks on what a server returns** (a wrong prefix would steer or cut traffic): never a default route; the prefix must cover the requested address or sit inside the requested prefix; it must not cover the WAN TE agent's address; one primary SRv6 instruction, a declared flavor, IPv6 segments, no more than the declared depth, outer destination equal to the first segment. A result that fails is refused and its lease released.
- `internal/devauth`: the dev-mode token credential, moved out of `internal/wante` so both binaries share it.

## How the acceptance criteria are met

Brief, WP7: "Declares capabilities, programs seg6 routes through netlink, renews leases, replays installed paths on reconnect, removes routes on release."

| Criterion | Where |
| --- | --- |
| Declares capabilities | `TestHelloDeclaresWhatTheHostCanDo` |
| Programs seg6 routes through netlink | Fake-kernel tests (`TestAnAnswerIsProgrammedIntoTheKernel` and the rest) for the logic; `TestNetlinkRoundTrip`, `TestNetlinkRoutesInAnotherTable` and `TestTheKernelPutsTheSegmentsInPathOrder` against a real kernel in a network namespace (`make test-netns`). The last one sends a packet and reads it off the wire: outer destination is the first segment, and the SRH lists the rest last-first, for `encap`, `encap.red`, and `encap.red` with one segment (no SRH) |
| Renews leases | `TestLeasesAreRenewedAndExtended`, `TestARouteGoesWhenItsLeaseRunsOut`, `TestTheAgentSaysALeaseExpired`, `TestLeasesKeepRunningOutWhileDisconnected` |
| Replays installed paths on reconnect | `TestAReconnectReplaysWhatIsInstalled` (every field of the replayed path, next agent tried), `TestAReplayCanReplaceOrWithdraw` |
| Removes routes on release | A withdrawal, a lapsed lease and a stop all remove the route (`TestAWithdrawalRemovesTheRouteAndAsksAgainLater`, `TestARouteGoesWhenItsLeaseRunsOut`, `TestStoppingReturnsTheHostToNaturalRouting`), and `TestStartRemovesRoutesLeftByAnEarlierRun` covers a crash. The agent never releases a path on its own initiative, because the route file says the host wants it |

Mutation checks: 29 mutations of the agent logic (flush, expiry boundaries, renewal timing, replace and withdraw, every guard, replay contents, mode mapping, agent rotation). Six survived at first; one was an equal mutant (removed), five were real gaps and now have tests.

## Decisions the brief did not specify

All in `docs/open-questions.md` (six rows). The ones you may want to change:

1. **Segment order.** netlink takes the segments last-first, so the agent reverses the path-order list. A round trip through netlink would hide a wrong order, so the netns test checks the packet.
2. **The `srh` bytes in the instruction are not used.** netlink takes a list and the kernel writes the header. The real-kernel test shows the kernel's reduced SRH has the same shape as WP6's `buildSRH` (the first segment left out, Segments Left equal to the list length), so a different endpoint that uses the bytes gets the same header.
3. **A service name gets no prefix check** beyond "not a default route and not the WAN TE agent". Anything stricter needs a per-route allowed range in the route file.
4. **Weighted instruction sets** (more than one primary) are refused; multipath routes are not built.
5. **Fail-closed profiles** (drop instead of falling back to natural routing when the host loses its agent) are not built.

## Not built

IPv4 SRv6 segments, L2 flavors, ECMP/weighted paths, `want_backup`, a local control API, mTLS (dev mode only, loopback unless `allow-non-loopback`), observed-bandwidth reporting.

## Limits of what I could test

The netns tests could not run on my machine: Docker Desktop's kernel is built without seg6 encapsulation. The packet-capture mechanics were checked there with a plain route; the seg6 assertions ran for the first time in CI. That run showed the segment order was right and that my first expectation of Segments Left for reduced encapsulation was wrong (the kernel counts the omitted first segment, as RFC 8986 does); the test now says so.

## CI results

All passed on PR #31: `lint, test, build`, `integration (postgres)` (which now includes `make test-netns` on the runner's kernel), `api (buf, generated code)`, `e2e (preflight)` and `changes`. The first two CI runs failed in the netns test, for the two test mistakes described above; the agent code did not change.
