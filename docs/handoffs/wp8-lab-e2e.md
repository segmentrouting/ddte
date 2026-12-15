# WP8 handoff: the lab and the end-to-end job

Two stacked PRs: #32 (WP8a, the lab's inputs and generator support) and #33 (WP8b, the traffic test, the CI job and the nightly definition; based on #32). No proto changed. WP9 (`dsdnctl`) waits for your review.

## What was built

**8a, the inputs**
- Generator: `dsdn.role: host` nodes in a containerlab topology are hosts, not routers; `stubs` in the params give each host its IPv6 network, which its router advertises as a prefix. The generated dataset is `srv6-labs-5-node` (five routers, two host networks, algorithm 0 and algorithm 128 with the delay metric).
- `lab/labgen`, `lab/tools/genlab`: generate each node's setup script from the same inputs: addresses, forwarding and seg6 sysctls, the router's own SIDs, and static routes to every other router's locators and the host networks, computed by an independent Dijkstra per algorithm (equal-cost paths become multipath).
- `lab/e2e`: the topology, params, node image, the generated scripts, and `lab.go` (addresses, the two profiles, the expected carriers). A unit test checks the expected carriers against `pkg/compute` on the dataset.

**8b, the traffic**
- `lab/e2e/stack_test.go`, `traffic_test.go` (build tag `e2e`): platform, replay collector and WAN TE agent in the test process; the real `dsdn-agent-linux` runs inside host-a; tcpdump runs in the routers.
- `lab/e2e/run.sh` (`make e2e-lab`): build the image and the agent, deploy with containerlab, run, print per-node diagnostics on failure, destroy.
- `e2e.yml`: Postgres, NATS, containerlab install, `make e2e-lab`, after the preflight.
- `xrd-nightly.yml`: deploys the lab from a runner-local topology (repository variable `XRD_TOPOLOGY`) and destroys it. **The live comparison is not written** and the step says so.

## How the exit criterion is met

Brief, WP8: "Minimal FRR/Linux topology with its generated dataset; CI job runs the end-to-end traffic test with packet-capture assertions; nightly job definition for the XRd lab." Exit criterion 2: "a Linux host running the Linux agent requests a path, programs a seg6 route, and packet capture on the transit nodes shows the expected SIDs."

| Step in `TestTrafficFollowsTheInstruction` | What the capture shows |
| --- | --- |
| No agent | host-a pings host-b; r2 sees the plain echo request, nothing is tunnelled anywhere |
| `low-delay` (Flex-Algo 128) | `ip route` on host-a shows `encap.red segs 1 [ fc00:1:5:: ]`; r3 and r4 see exactly that outer destination; r2 sees no echo request at all |
| `avoid-r2` | `encap.red segs 1 [ fc00:0:3:5:: ]`; r3 sees `fc00:0:3:5::` and sends on `fc00:0:5::` (its uN shifted the carrier); r4 sees only `fc00:0:5::`; r2 sees nothing |
| Agent stopped | `ip -6 route show proto 201` is empty |

Both carriers equal what `pkg/compute` returns (`lab_test.go`) and what the WAN TE agent answers (`TestTheStackAnswersWithTheExpectedCarriers`).

## Decisions the brief did not specify

In `docs/open-questions.md` (WP8 rows):

1. **Plain Linux routers, not FRR** (your choice): generated static routes, no routing daemon. The brief says FRR/Linux; this deviates by decision.
2. **Five routers, two paths** (your choice): r1-r2-r5 is the IGP's best at 10 ms, r1-r3-r4-r5 costs more and takes 1.5 ms. My first hand-worked carrier for avoid-r2 was wrong (`fc00:0:4:5::`); the library's `fc00:0:3:5::` is right, because r3's shortest path to r5 runs through r4. The unit test caught it.
3. **Edge routers decapsulate with `End.DT6`**, transit routers are uN (`End` with `next-csid`).
4. **seg6local routes sit on a dummy interface `sr0`**, not `lo`. This was found in CI: with `dev lo` the first uSID router dropped every steered packet (`Ip6InNoRoutes` rose per packet, though `ip route get` succeeded). A probe in the failing job showed DT6 and DX6 on `eth2` or `eth3` worked and on `lo` did not. I did not find the kernel code path that explains it; the fix is empirical.
5. **Hosts and stubs** are declared in the topology label and the params.

## Not built

- The XRd nightly's live comparison (GoBMP peering with XRd, feeding the platform, comparing the TE scenarios with the routers' own forwarding). It cannot run without your runner, and I did not want to invent its inputs.
- A mutation pass over `labgen` and the generator's host code. The traffic test exercises them end to end, but I did not run the mutation check I ran for WP7.
- uA (End.X) forwarding in the lab and a path that needs a uA waypoint. Not needed for the two profiles.
- FRR, IPv4, more than one host per router.

## Limits of what I could test

Docker Desktop's kernel has no seg6, so the lab cannot run on this Mac. The control-plane half runs locally (`go test -tags e2e -run Stack ./lab/e2e`); everything with a kernel ran for the first time in CI. Three CI rounds were needed on #33: (1) the agent was never stopped, because `pkill` matched a process name the kernel truncates to 15 characters, and the platform's shutdown then hung; (2) the `lo` problem above, found by capturing on every router and printing drop counters; (3) pass. The unverified assumption that End with next-csid needs an SRH was wrong in the helpful direction: the kernel source and the capture agree it shifts the destination without one, so reduced encapsulation works.

## CI results

PR #32: `lint, test, build`, `integration (postgres)`, `e2e (preflight)` and `changes` passed (`api` skipped).
PR #33: `integration (postgres)`, `e2e` (including the five-router traffic test, 10 s) passed. See the PR for the final state of `lint, test, build` and `api`.

## For your review

- Containerlab is installed by `curl https://get.containerlab.dev | sudo bash` in the e2e job (unpinned, BSD-3, a tool not a dependency). Say if you want a pinned version or checksum.
- The nightly needs the runner registered and `XRD_TOPOLOGY` set before it does anything.
