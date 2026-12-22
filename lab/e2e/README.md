# lab/e2e

The minimal end-to-end lab: five Linux routers and two hosts in containerlab, and the test that sends traffic through it. See `lab/README.md` for what the machine needs.

```
                    r2
                 10 /  \ 10        IGP metric 10 on every link
       host-a -- r1      r5 -- host-b
                 10 \  / 10
                    r3 -- r4
```

host-a reaches host-b along r1-r2-r5 by default (IGP cost 20, 10 ms). r1-r3-r4-r5 costs 30 but takes 1.5 ms, so a delay-minimizing Flex-Algo (128) prefers it.

| File | What it is |
| --- | --- |
| `topology.yaml`, `params.yaml` | The inputs. The dataset and the node scripts are generated from them |
| `nodes/*.sh` | Generated: each node's addresses, forwarding sysctls, uSID routes and static routes |
| `Dockerfile` | The node image: Ubuntu with iproute2, tcpdump, ping |
| `lab.go` | The addresses, the three intent templates, the operator attribute and the carriers the test expects |
| `lab_test.go` | The expected carriers equal what `pkg/compute` computes from the dataset |
| `stack_test.go`, `traffic_test.go` | Build tag `e2e`: the control plane in-process, then the traffic test |
| `run.sh` | Builds, deploys, runs the test, prints diagnostics on failure, destroys the lab |

## What the traffic test checks

Before any traffic, the test registers an operator attribute, `country_codes` (a list of strings on links), and sets it through the operator API on every link: both links through r2 carry `BEL`, the others carry other countries (invented lab data, `LinkCountries` in `lab.go`).

1. With no agent, host-a's ping to host-b goes through r2 and nothing is tunnelled.
2. **low-delay** (Flex-Algo 128): the Linux agent programs `encap.red` with one SID, `fc00:1:5::`. r3 and r4 see that address as the outer destination; r2 sees nothing.
3. **avoid-r2** (`!(node.name in ["r2"])`): the SID is `fc00:0:3:5::` (uN of r3, then uN of r5). r3 sees it whole and forwards it shifted, `fc00:0:5::`; r4 sees only the shifted one; r2 sees nothing.
4. **avoid-bel** (`!link.attributes.country_codes.exists(c, c == "BEL")`): the links through r2 are excluded by their attribute value, so the path and the SID are the same as for avoid-r2, `fc00:0:3:5::`, and r2 sees nothing.
5. After the agent stops, its routes are gone.

## Running it

On Linux with Docker, containerlab and passwordless sudo, and a throwaway Postgres and NATS (see `make test-integration`):

```sh
make e2e-lab
```

The control-plane half needs no containers: `go test -tags e2e -run Stack ./lab/e2e`.

## Regenerating

```sh
go run ./lab/tools/gendataset -topology lab/e2e/topology.yaml -params lab/e2e/params.yaml -out lab/datasets/srv6-labs-5-node
go run ./lab/tools/genlab -topology lab/e2e/topology.yaml -params lab/e2e/params.yaml -out lab/e2e/nodes
```

## Kernel behavior that shaped the scripts

- Routers with a host attached decapsulate with `End.DT6`; the others are uN transit nodes (`End` with `next-csid`).
- seg6local routes sit on a dummy interface `sr0`. On `lo` the kernel looked up no route after the action and dropped every packet.
- End with `next-csid` works on a packet with no SRH (the reduced encapsulation of a single carrier): it shifts the destination and forwards.
