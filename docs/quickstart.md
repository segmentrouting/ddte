# Quickstart

This page walks thru a pair of scenarios to quickly get DDTE running on either your machine or an Ubuntu host or VM. The quickstart topologies run DDTE in dev mode with static tokens and plaintext gRPC between components. It should only be used in a lab or development laptop.

## Linux topology for laptop

The DDTE v1.0 release supports TE-Agent topology feed via either IOS-XR SL-API or BMP to a central platform instance. The laptop topology runs linux containers with SRv6 'seg6' enabled and uses a replay collector to push test topology data into the platform Postgres database. With that setup the user can use the `ddtectl` command line tool to make path requests from a laptop or from inside one of the linux containers:

```
 dataset ──replay──▶ NATS ──▶ platform ◀──── ddtectl (operator: topology)
 (BGP-LS messages)           (topology,           ▲
                              identity,           │ topology feed
                              operator API)       │
                                  ▲          TE agent ◀──── ddtectl path request
                                  │               ▲              or the Linux agent on a host
                               Postgres             └── hosts ask for a path, get an instruction
```

- **Replay** (`ddte-replay`) publishes a recorded or generated BGP-LS dataset to NATS, the way a gRPC collector or GoBMP would from live routers. The platform builds the same graph either way.
- **Platform** (`ddte-platform`) turns those messages into a topology graph in Postgres and serves it, the identity policy and the operator API (attributes). The **registry** (`ddte-registry`) holds the intent templates and the color map, and the TE agent watches it.
- **TE agent** (`ddte-te-agent`) follows the platform's topology and answers path requests from endpoints with an SRv6 instruction.
- **Endpoints** ask for paths. `ddtectl path request` asks as a one-off; the Linux agent (`ddte-agent-linux`) asks and programs the route on a real host.

## Pick a path

| You want | Go to | Needs |
| --- | --- | --- |
| The platform and TE agent on one machine, with a synthetic 7 or 22 node dataset | [Docker Compose](#1-docker-compose) | Docker with compose, openssl, Go |
| Linux containers with seg6 routes and packets on the wire | [The 5-node lab](#3-real-traffic-the-5-node-lab) | A Linux machine, kernel 6.6 or later, containerlab |
| A Linux host sending traffic over live XRd routers on paths DDTE computed | [Live routers](#4-live-routers-a-linux-headend-over-an-xrd-lab) | Section 3's needs, plus the srv6-labs DDTE 7-node XRd lab |

Docker Desktop on macOS runs sections 1 and 2 but not sections 3 and 4: its Linux kernel has no seg6 support. Use a Linux machine or VM for those.

## The datasets

| Dataset | Routers | Use it for |
| --- | --- | --- |
| `srv6-labs-22` | 17 IS-IS routers (`xrd01` to `xrd18`, with gaps in the numbering) and 7 external BGP nodes; the lab is named 22-node | The TE scenarios: default IGP, Flex-Algo 128/129/130, lowest latency, include or avoid a router, an operator attribute. `lab/datasets/srv6-labs-22/scenarios/README.md` explains each |
| `srv6-labs-7-node` | 7 (`xrd01` to `xrd07`) | The smallest dataset to reason about by hand; Flex-Algo 128 and 129 |
| `srv6-labs-7-node-parallel` | 7, with a second link between `xrd01` and `xrd05` | Parallel links |
| `srv6-labs-5-node` | 5 (`r1` to `r5`) plus two host networks | The Linux lab in section 3 |

Every router `N` in the 22 and 7 node datasets has the loopback `fc00:0:N::1`. A path request names an address; DDTE finds the router that advertises it.

Test topologies are based on *`srv6-labs`* XRd reference [topologies](https://github.com/segmentrouting/srv6-labs/tree/main/2-use-case-topologies/xrd)

## 1. Docker Compose 
The Docker Compose scenario launches DDTE with a recorded BGP-LS topology dataset exported from the 22-node srv6-labs instance (17 IS-IS routers plus external BGP speakers). The 5-node lab in section 3 uses a generated, synthetic dataset.

**Requires:**
Docker with compose, openssl, make, and Go 1.27.5 or newer (check `go version`). 

Download and install Go [from here](https://go.dev/doc/install) and put `/usr/local/go/bin` on your `PATH`. The first `make build` downloads Go modules from `proxy.golang.org`, so the host needs internet access (or a `GOPROXY` that works for you).

Clone the DDTE repo and build the `ddtectl` CLI and other binaries
```sh
git clone https://github.com/segmentrouting/ddte && cd ddte
make build                                     
```

Configure DDTE deployment with synthetic topology data and path selection intent templates
```sh
deploy/dev/gen-dev-config.sh --dataset srv6-labs-22 --intent-templates plain,avoid-xrd03,flex-128
```

Deploy DDTE
```sh
docker compose -f deploy/compose/compose.yaml up --build -d
```

The first build takes a few minutes. When it is up, `docker compose -f deploy/compose/compose.yaml ps -a` shows nats, postgres, platform and te-agent running and the replay container exited with status 0. The platform restarts a few times at first, until the replay has created the bus stream; that is normal.

**Replay** is a one-shot container that publishes the recorded BGP-LS dataset onto the NATS bus, standing in for a live collector such as GoBMP, and then exits. The platform builds its topology from what it publishes. //Bruce: this is redundant with the earlier explanation. we should delete it here or the previous instance

### TE intent templates

A **intent template** is a named intent: the conditions a path must meet. A host or PE asks for a path by intent template name, and DDTE computes the answer against the topology. This short exercise uses three:

| Intent template | What it asks for | How it is defined |
| --- | --- | --- |
| `plain` | No conditions. Use the routers' own shortest path ("natural routing"). | no options |
| `avoid-xrd03` | Any path except through router `xrd03`. | `--node-filter '!(node.name in ["xrd03"])'` |
| `flex-128` | Use Flex-Algo 128, the routers' own low-delay plane (a topology the routers compute themselves over links tagged with a color). | `--flex-algo 128` |

The names are just labels; you could call the second one `no-03`. Setting them up is a two step process:

1. **The policy** decides which intent template names the host identity may use. `--intent-templates plain,avoid-xrd03,flex-128` on `gen-dev-config.sh` writes that list. A request for a name not on the list fails with `OUT_OF_POLICY`. The script's default list is `plain,low-delay,avoid-r2`, which fits the 5-node Linux lab, not this dataset.
2. **The intent template itself** is created with `ddtectl intent-template create` (see "Create intent templates" below). A name that is in the policy but was never created has nothing to apply.

To change the list later, run `gen-dev-config.sh --force` with the new names and `docker compose ... up -d --force-recreate platform`.

### The part of the topology these examples use

The recording has 17 ISIS routers and 108 links (as `topology show` counts them). These examples touch only six routers. This is a partial map, drawn from the dataset; every link shown has IGP metric 1:

```
          xrd01 ------------ xrd03 ------------ xrd18
            |               /     \               |
            |              /       \              |
          xrd04 ----------+         +----------- xrd15
            |                                     |
            +------------- xrd16 -----------------+
```

Real links: xrd01-xrd03, xrd01-xrd04, xrd03-xrd04, xrd03-xrd15, xrd03-xrd18, xrd04-xrd16, xrd15-xrd16, xrd15-xrd18. The full list is in `topology show links`.

- **plain, xrd01 to xrd18:** the shortest path is `xrd01 > xrd03 > xrd18` (2 hops). The routers already take it, so DDTE answers with one SID: "go to xrd18".
- **avoid-xrd03, xrd01 to xrd18:** that path is no longer allowed. The best path left is `xrd01 > xrd04 > xrd16 > xrd15 > xrd18`. The routers' own shortest path would still go through xrd03, so DDTE adds a waypoint: "go to xrd16 (by the shortest path), then to xrd18". That is two SIDs in one carrier.
- **flex-128, xrd18 to xrd16:** Flex-Algo 128 is a separate routing plane the routers already compute. DDTE just names it: one SID, in the 128 block.

### Look at the topology
//Bruce: why do we have this heading? Are we telling the reader they must look at the topology?

`gen-dev-config.sh` made two tokens, which are two different identities. `ddtectl` always acts as whoever `DDTE_CTL_TOKEN` names:

| Token (in `deploy/compose/.env`) | Identity | What it can do |
| --- | --- | --- |
| `DDTE_OPS_TOKEN` | operator / admin | Read the topology and register attributes (the platform). |
| `DDTE_HOST_TOKEN` | a host endpoint | Ask for paths, but only with the intent templates the policy allows for it. The operator APIs (topology, attributes, intent templates) refuse it. |

Intent templates and colors live in the registry, which serves mTLS only: there the operator is the operator certificate (`certs/operator-client.pem`), not a token. Point `ddtectl` at it with the three TLS settings below; the platform commands still use the token.

The platform keeps only the tokens' hashes (in `policy.yaml`), so a leaked policy file is not a leaked token. In this guide you use the operator token to look around and set up intent templates, then the host token to ask for paths, as a real host would.

```sh
export DDTE_CTL_TOKEN=$(sed -n 's/^DDTE_OPS_TOKEN=//p' deploy/compose/.env)
export DDTE_CTL_TLS_CA=deploy/compose/certs/ca.pem DDTE_CTL_TLS_CERT=deploy/compose/certs/operator-client.pem DDTE_CTL_TLS_KEY=deploy/compose/certs/operator-client.key

bin/ddtectl topology show
```

Optional: to type `ddtectl` instead of `bin/ddtectl`, run `export PATH="$PWD/bin:$PATH"` (this shell only) or `sudo install bin/ddtectl /usr/local/bin/`. The examples below keep the `bin/` prefix.

```
Topology sequence 1342        (your number will differ)

ELEMENT                 COUNT
bgp nodes               7
bgp peering links       12
links                   108
nodes                   17
prefix advertisements   273
prefixes                143
```

Here `nodes` are the link-state (IS-IS) routers, and `bgp nodes` are the external BGP speakers seen in the BGP peering data. `topology show nodes`, `links` and `prefixes` list the elements, and `-o json` gives the full detail for scripts. A link with no measured delay shows `-`, never `0us`: DDTE treats a missing value as missing.

### Create intent templates

`gen-dev-config.sh` did not create any intent templates. It wrote the policy, which is only an allow-list of intent template *names* the host may use. The intent templates themselves, the actual conditions, don't exist until you create them, and that is what the commands below do. (Think of the policy as a guest list and the intent template as the thing being asked for.) Create the three intent templates from the table above, using exactly the names the policy allows:

```sh
bin/ddtectl intent-template create plain
bin/ddtectl intent-template create flex-128 --flex-algo 128
bin/ddtectl intent-template create avoid-xrd03 --node-filter '!(node.name in ["xrd03"])'
bin/ddtectl intent-template list
```

### Ask for paths

Switch to the host token. DDTE computes the answer against the topology; `ddtectl` prints it and programs nothing. This is the other token, the host token from the table above, so you are now acting as a host rather than as the operator.

```sh
export DDTE_CTL_TOKEN=$(sed -n 's/^DDTE_HOST_TOKEN=//p' deploy/compose/.env)

# Natural routing, xrd01 to xrd18: one SID, the routers' own shortest path.
bin/ddtectl path request fc00:0:18::1 --intent-template plain --source fc00:0:1::1
```
```
Destination prefix:  fc00:0:18::1/128
Intent template:     plain
Instruction 1:       H_ENCAPS_RED
  Outer destination: fc00:0:18::
  Segments:          fc00:0:18::
  SRH:               none (a single carrier in the outer destination)
Metrics:             igp 2, hops 2, delay 35us
```

```sh
# Avoid xrd03: the shortest path no longer works, so DDTE adds a waypoint.
bin/ddtectl path request fc00:0:18::1 --intent-template avoid-xrd03 --source fc00:0:1::1
#   Outer destination: fc00:0:16:18::     (the uN of xrd16, then the uN of xrd18)

# Flex-Algo 128 from xrd18 to xrd16: one SID in the 128 block.
bin/ddtectl path request fc00:0:16::1 --intent-template flex-128 --source fc00:0:18::1
#   Outer destination: fc00:1:16::
```

Read the carrier like this: `fc00:0:16:18::` is a 32-bit block (`fc00:0`, algorithm 0), then two 16-bit slots: go to router 16 by its shortest path, then to router 18. `fc00:1:16::` is the same idea in algorithm 128's block (`fc00:1`). `lab/datasets/srv6-labs-22/scenarios/README.md` walks through the currently supported use cases.

These three are the TE scenarios called default-igp, avoid-node and flex-128 in `lab/datasets/srv6-labs-22/scenarios/README.md`. The test suite checks all of them in CI against the same dataset.

### The 7-node dataset

```sh
docker compose -f deploy/compose/compose.yaml down -v
deploy/dev/gen-dev-config.sh --force --dataset srv6-labs-7-node
docker compose -f deploy/compose/compose.yaml up -d
```

Router names are `xrd01` to `xrd07` and the loopbacks are `fc00:0:N::1`, so for example, after `bin/ddtectl intent-template create plain` (with the operator certificate), `bin/ddtectl path request fc00:0:4::1 --intent-template plain --source fc00:0:1::1` works with the host token. The default policy allows the intent templates `plain`, `low-delay` and `avoid-r2`; pass `--intent-templates` to choose others. This dataset has Flex-Algo 128 and 129 only. Use the operator certificate for `intent-template create` and the host token for `path request`, as in the sections above.

### Inside the network, and clean up

`ddtectl` also runs as a container on the compose network, which is useful when you have no Go toolchain or built binary on the host, or want to reach the platform and the agent by their service names. The container acts as the operator (it is given `DDTE_OPS_TOKEN`) and is how the smoke test runs:

```sh
docker compose -f deploy/compose/compose.yaml run --rm ctl intent-template list
```

Replay the dataset again with `docker compose -f deploy/compose/compose.yaml run --rm replay` (it publishes the same recorded messages again, and the platform ends up with the same topology, so replaying twice changes nothing). To stop and delete everything, including the stored topology: `docker compose -f deploy/compose/compose.yaml down -v`. The generated `.env`, `policy.yaml` and `certs/` in `deploy/compose/` are ignored by git.

More in `deploy/compose/README.md`.

## 2. Kubernetes with Helm

**Requires:**
Docker, kubectl, helm, and a k8s cluster. These steps use kind, a local cluster in Docker.

```sh
git clone https://github.com/segmentrouting/ddte && cd ddte

# Build the images and load them into the cluster.
for c in ddte-platform ddte-te-agent ddtectl; do
  docker build -f deploy/docker/Dockerfile --build-arg CMD=$c -t ddte/${c#ddte-}:dev .
done
docker build -f deploy/docker/Dockerfile --build-arg CMD=ddte-replay --target replay -t ddte/replay:dev .
docker tag ddte/ddtectl:dev ddte/ctl:dev
kind create cluster --name ddte
kind load docker-image --name ddte ddte/platform:dev ddte/te-agent:dev ddte/replay:dev ddte/ctl:dev

helm install ddte deploy/helm/ddte --namespace ddte --create-namespace --wait \
  --set dataset=srv6-labs-22 \
  --set 'policy.host.intentTemplates={plain,avoid-xrd03,flex-128}'
```

On a cluster that pulls from a registry, push the images and set `images.platform`, `images.teAgent`, `images.replay` (and use the registry's name for the `ctl` image) instead of the `kind load` step.

The chart makes its own tokens, a policy of token hashes, and NATS certificates, and keeps them across upgrades. Read the tokens and reach the services:

```sh
export OPS=$(kubectl -n ddte get secret ddte-tokens -o jsonpath='{.data.operator-token}' | base64 -d)
export HOST=$(kubectl -n ddte get secret ddte-tokens -o jsonpath='{.data.host-token}' | base64 -d)
kubectl -n ddte port-forward svc/ddte-platform 8443:8443 &
kubectl -n ddte port-forward svc/ddte-registry 8445:8445 &
kubectl -n ddte port-forward svc/ddte-te-agent 8444:8444 &

DDTE_CTL_TOKEN=$OPS  bin/ddtectl topology show
kubectl -n ddte get secret ddte-operator-tls -o jsonpath='{.data.tls\.crt}' | base64 -d > operator.crt
kubectl -n ddte get secret ddte-operator-tls -o jsonpath='{.data.tls\.key}' | base64 -d > operator.key
kubectl -n ddte get secret ddte-operator-tls -o jsonpath='{.data.ca\.crt}' | base64 -d > ca.crt
DDTE_CTL_TLS_CA=ca.crt DDTE_CTL_TLS_CERT=operator.crt DDTE_CTL_TLS_KEY=operator.key bin/ddtectl intent-template create plain
DDTE_CTL_TOKEN=$HOST bin/ddtectl path request fc00:0:18::1 --intent-template plain --source fc00:0:1::1
```

Everything after that is the same as in section 1. Remove it with `helm uninstall ddte -n ddte` or `kind delete cluster --name ddte`. `helm template ddte deploy/helm/ddte` renders plain manifests if you prefer to apply those. More in `deploy/helm/README.md`.

## 3. Real traffic: the 5-node lab

This is the end-to-end test that CI runs. A Linux host asks the control plane for a path, programs a seg6 route with the Linux agent, and packet capture on the routers shows the SIDs. It needs a real Linux kernel with seg6 support, so use a Linux machine or VM, not Docker Desktop.

You need: Linux with kernel 6.6 or later, Docker, [containerlab](https://containerlab.dev/install/), Go, passwordless `sudo`, and `iproute2` that understands `next-csid`. Check the machine first:

```sh
lab/preflight.sh        # exit status 0 means this machine can run the lab
```

The lab test needs a throwaway Postgres and NATS on loopback:

```sh
docker run -d --name ddte-test-pg -e POSTGRES_HOST_AUTH_METHOD=trust -e POSTGRES_USER=ddte -e POSTGRES_DB=ddte \
  -p 127.0.0.1:15432:5432 apache/age:release_PG18_1.7.0
docker run -d --name ddte-test-nats -p 127.0.0.1:14222:4222 nats:2.11 -js

export DDTE_TEST_POSTGRES_DSN='postgres://ddte@127.0.0.1:15432/ddte?sslmode=disable'
export DDTE_TEST_NATS_URL=nats://127.0.0.1:14222
make e2e-lab        # builds, deploys the lab, runs the test, destroys the lab
```

`make e2e-lab` builds the lab image and the Linux agent, deploys five Linux routers and two hosts with containerlab, runs the platform and TE agent inside the test, starts `ddte-agent-linux` in `host-a`, and checks what each router sees. A passing run logs, among the test names:

```
host-a route: 2001:db8:bb::/64  encap seg6 mode encap.red segs 1 [ fc00:1:5:: ] dev eth1 ...
r1 saw tunnelled echo requests to fc00:1:5::
r2 saw no echo requests
r3 saw tunnelled echo requests to fc00:1:5::
...
host-a route: 2001:db8:bb::/64  encap seg6 mode encap.red segs 1 [ fc00:0:3:5:: ] dev eth1 ...
r3 saw tunnelled echo requests to fc00:0:3:5::, fc00:0:5::
r4 saw tunnelled echo requests to fc00:0:5::
r2 saw no echo requests
```

The topology is two paths from `host-a` to `host-b`: through r2 (the IGP's best, 10 ms) and through r3 and r4 (longer, 1.5 ms). A delay-minimizing Flex-Algo intent template and an "avoid r2" intent template each steer traffic off r2. In the second case r3's uN shifts the carrier from `fc00:0:3:5::` to `fc00:0:5::`.

### Explore the lab by hand

To keep the lab up, deploy it yourself and run the test against it, or just look at the generated pieces:

```sh
sudo containerlab deploy -t lab/e2e/topology.yaml        # after building the image: docker build -t ddte-lab-node:latest lab/e2e
docker exec clab-ddte-e2e-host-a ping -6 -c 3 2001:db8:bb::2
docker exec clab-ddte-e2e-r3 tcpdump -n -i any ip6
docker exec clab-ddte-e2e-host-a ip -6 route show proto 201     # the agent's routes, once it runs
sudo containerlab destroy -t lab/e2e/topology.yaml --cleanup
```

`lab/e2e/README.md` has the diagram, what each file is, and the kernel behavior that shaped the scripts.

## 4. Live routers: a Linux headend over an XRd lab

This is the pre-MVP test. DDTE takes its topology from live XRd routers through GoBMP, a Linux host asks it for paths, the Linux agent programs them as seg6 routes on the host, and the traffic crosses the routers on the computed paths. The routers are transit only: DDTE programs nothing on them (XR headends are roadmap item 7). The v0.1 live lab test (`docs/handoffs/v0.1.md`) checked DDTE's answers against live topology but never programmed a host; this section closes that gap.

**You need:**
- The DDTE 7-node XRd lab, [`2-use-case-topologies/ddte`](https://github.com/segmentrouting/srv6-labs/tree/main/2-use-case-topologies/ddte) in srv6-labs, and a Linux machine that runs containerlab and XRd. The XRd images are not redistributable; you need your own (`ios-xr/xrd-control-plane:25.4.2`).
- On the same machine: Docker with compose, openssl, Go, this repository built (`make build`), and a kernel with seg6 support (`lab/preflight.sh`). The routers are XRd, but the hosts use the kernel's seg6.

### The lab

```
                 r2--r3--r4
                /  \\  /   \
        h1 -- r1     X     r7 -- h2
                \   / \\    /
                 \_r5__r6_/
```

Seven IS-IS routers with SRv6 uSID, every IGP metric 1. X is two crossing links: xrd02 to xrd06 (two parallel links) and xrd05 to xrd04. The links `xrd02`-`xrd06` (both), `xrd05`-`xrd04` and `xrd05`-`xrd06` have a delay of 50 us; the others, 10 us. Flex-Algo 128 minimizes delay over every link; Flex-Algo 129 uses the IGP metric and avoids xrd05. The lab's README has the details.

| Host | Behind | Address |
| --- | --- | --- |
| `h1` (the headend) | `xrd01` | `fc00:0:101:1::2` |
| `h2` (the destination) | `xrd07` | `fc00:0:107:1::2` |

The host networks are passive IS-IS interfaces, so they reach BGP-LS: DDTE finds a host's router from the advertised prefix that contains its address. The route reflectors `xrd05` and `xrd06` send BMP to `172.20.7.1:5000`, the gateway of the lab's management network `mgmt7`, which is the machine running containerlab, where GoBMP listens. The containers are named `xrd01` to `xrd07`, `h1` and `h2`.

This section asks for six paths from `h1` to `h2`:

| Intent template | What it asks for | Path | Carrier |
| --- | --- | --- | --- |
| `plain` | Natural routing | One of three 3-hop routes (ECMP) | `fc00:0:7::` |
| `low-delay` | Lowest delay, computed by DDTE | `xrd01 > xrd02 > xrd03 > xrd04 > xrd07` (40 us; the 3-hop routes are 70 us) | `fc00:0:3:7::` |
| `flex-128` | Flex-Algo 128, the routers' own lowest-delay plane | The same route | `fc00:1:7::` |
| `avoid-xrd05` | Any path except through `xrd05` | `xrd01 > xrd02 > xrd06 > xrd07` | `fc00:0:2:7::` |
| `flex-129` | Flex-Algo 129, the routers' own plane without `xrd05` | The same route | `fc00:2:7::` |
| `avoid-xrd06` | Any path except through `xrd06` | `xrd01 > xrd05 > xrd04 > xrd07` | `fc00:0:4:7::` |

The pairs show natural routing first. When the routers already compute the plane an intent asks for, DDTE names it with one uSID (`fc00:1:7::`); when they do not, DDTE computes the path and adds the fewest waypoints that make the routers' shortest paths follow it (`fc00:0:3:7::`: to `xrd03`, then to `xrd07`).

### Deploy the lab

```sh
git clone https://github.com/segmentrouting/srv6-labs
cd srv6-labs/2-use-case-topologies/ddte
sudo containerlab deploy -t topology.yaml
```

The routers take a few minutes to boot. When `docker exec h1 ping -6 -c 3 fc00:0:107:1::2` succeeds, the lab is up.

### Start DDTE with GoBMP and no replay

Back in this repository, write the policy. Its default source and destination prefix, `fc00::/16`, covers both hosts; the list of intent templates is the six above:

```sh
deploy/dev/gen-dev-config.sh --force --intent-templates plain,low-delay,flex-128,avoid-xrd05,flex-129,avoid-xrd06
```

The TE agent publishes its port on loopback only, so `h1` cannot reach it there. A small override file, kept outside the repository, also attaches the TE agent to the lab's management network:

```sh
cat > ~/ddte-live-lab.yaml <<'YAML'
services:
  te-agent:
    networks: [default, lab]
networks:
  lab:
    name: mgmt7
    external: true
YAML
```

Start the stack. Naming the services leaves out the replay, so no recorded topology mixes with the live one; `down -v` first clears anything an earlier run stored:

```sh
COMPOSE="docker compose -f deploy/compose/compose.yaml -f $HOME/ddte-live-lab.yaml --profile live"
$COMPOSE down -v
$COMPOSE up --build -d nats postgres platform registry te-agent gobmp
```

The routers' BMP sessions come up within a minute of GoBMP starting.

### Check the topology

```sh
export DDTE_CTL_TOKEN=$(sed -n 's/^DDTE_OPS_TOKEN=//p' deploy/compose/.env)
bin/ddtectl topology show
bin/ddtectl topology show prefixes | grep 'fc00:0:10[17]:1'
bin/ddtectl topology show links
```

`topology show` counts 7 nodes and 40 links: each of the ten links, in each direction, in IPv4 and IPv6. Both host networks must be in the prefix list, and `topology show links` shows the delays, 10us and 50us. If the topology stays empty, read GoBMP's log (`$COMPOSE logs gobmp`) and check the BMP sessions on `xrd05` and `xrd06`.

### Create the intent templates

With the operator certificate, as in section 1:

```sh
export DDTE_CTL_TLS_CA=deploy/compose/certs/ca.pem DDTE_CTL_TLS_CERT=deploy/compose/certs/operator-client.pem DDTE_CTL_TLS_KEY=deploy/compose/certs/operator-client.key
bin/ddtectl intent-template create plain
bin/ddtectl intent-template create low-delay --cost 'link.delay_us'
bin/ddtectl intent-template create flex-128 --flex-algo 128
bin/ddtectl intent-template create avoid-xrd05 --node-filter '!(node.name in ["xrd05"])'
bin/ddtectl intent-template create flex-129 --flex-algo 129
bin/ddtectl intent-template create avoid-xrd06 --node-filter '!(node.name in ["xrd06"])'
```

### Ask for paths

Before programming anything, ask as the host would, with the host token. `ddtectl` prints the answer and programs nothing:

```sh
export DDTE_CTL_TOKEN=$(sed -n 's/^DDTE_HOST_TOKEN=//p' deploy/compose/.env)
for t in plain low-delay flex-128 avoid-xrd05 flex-129 avoid-xrd06; do
  echo "== $t"; bin/ddtectl path request fc00:0:107:1::2 --intent-template $t --source fc00:0:101:1::2 | grep 'Outer destination'
done
```

Each outer destination must match the carrier in the table above.

### Run the Linux agent on h1

The agent reads the routes it should keep installed from a file, asks the TE agent for each, and programs the answer as a seg6 route. Build it with no C library dependency, since `h1` runs Alpine, and copy it in:

```sh
CGO_ENABLED=0 go build -o bin/ddte-agent-linux ./cmd/ddte-agent-linux
docker cp bin/ddte-agent-linux h1:/usr/local/bin/

AGENT=$(docker inspect -f '{{(index .NetworkSettings.Networks "mgmt7").IPAddress}}' ddte-te-agent-1):8444
HOST_TOKEN=$(sed -n 's/^DDTE_HOST_TOKEN=//p' deploy/compose/.env)

cat > /tmp/routes.yaml <<'YAML'
routes:
  - name: to-h2
    address: fc00:0:107:1::2
    intent_template: plain
    interface: eth1
    source: fc00:0:101:1::2
YAML

start_agent() {
  docker exec -d -e DDTE_AGENT_LINUX_TOKEN=$HOST_TOKEN h1 sh -c \
    "exec ddte-agent-linux -dev -allow-non-loopback -agents $AGENT -routes-file /routes.yaml -source-addresses fc00:0:101:1::2 -endpoint-name h1 >/agent.log 2>&1"
}
use_template() {     # use_template <intent template>: restart the agent with another intent template
  sed -i "s/intent_template: .*/intent_template: $1/" /tmp/routes.yaml
  docker cp /tmp/routes.yaml h1:/routes.yaml
  docker exec h1 pkill -TERM -f ddte-agent-linux     # the agent removes its routes as it stops
  sleep 1; start_agent; sleep 3
  docker exec h1 ip -6 route show proto 201
}

docker cp /tmp/routes.yaml h1:/routes.yaml
start_agent; sleep 3
docker exec h1 ip -6 route show proto 201
```
```
fc00:0:107:1::2  encap seg6 mode encap.red segs 1 [ fc00:0:7:: ] dev eth1 ...
```

If no route appears, read the agent's log: `docker exec h1 cat /agent.log`.

### Watch the packets in transit

Keep a ping running from `h1` and capture with this machine's tcpdump inside each container's network namespace (containerlab names them after the containers). The filter `ip6 proto 41` matches only encapsulated packets, an IPv6 header carrying another IPv6 packet, so the replies, which return by plain IPv6 routing, do not show:

```sh
docker exec -d h1 ping -6 fc00:0:107:1::2
cap() { echo "== $1"; sudo ip netns exec "$1" timeout 3 tcpdump -lni any -c 4 'ip6 proto 41' 2>/dev/null; }
cap h1          # leaving the host: the outer destination is the carrier
for r in xrd02 xrd03 xrd04 xrd05 xrd06; do cap $r; done
```

With `plain`, the routers hash the ping onto one of the three equal-cost routes, and the routers on it show packets to `fc00:0:7::`. Now try each intent template and capture again:

```sh
use_template low-delay      # segs 1 [ fc00:0:3:7:: ]
for r in xrd02 xrd03 xrd04 xrd05 xrd06; do cap $r; done
```

| Intent template | Encapsulated packets seen on | Seen nothing |
| --- | --- | --- |
| `low-delay` | `xrd02` (`fc00:0:3:7::`), `xrd03` (`fc00:0:3:7::` in, `fc00:0:7::` out), `xrd04` (`fc00:0:7::`) | `xrd05`, `xrd06` |
| `flex-128` | `xrd02`, `xrd03`, `xrd04`, all `fc00:1:7::` | `xrd05`, `xrd06` |
| `avoid-xrd05` | `xrd02` (`fc00:0:2:7::` in, `fc00:0:7::` out), `xrd06` (`fc00:0:7::`) | `xrd03`, `xrd04`, `xrd05` |
| `flex-129` | `xrd02`, `xrd06`, all `fc00:2:7::` | `xrd03`, `xrd04`, `xrd05` |
| `avoid-xrd06` | `xrd05` (`fc00:0:4:7::`), `xrd04` (`fc00:0:4:7::` in, `fc00:0:7::` out) | `xrd02`, `xrd03`, `xrd06` |

Where a carrier changes inside a router, that router's uN was the active uSID: it consumed it and shifted the next one into place. `xrd07` decapsulates on its own uN and hands the inner packet to `h2`.

### Watch DDTE react

With `avoid-xrd06` in place, shut the link the path uses between `xrd05` and `xrd04`:

```sh
docker exec -it xrd05 /pkg/bin/xr_cli.sh      # then: configure / interface GigabitEthernet0/0/0/1 / shutdown / commit / end
docker exec h1 ip -6 route show proto 201     # within seconds: segs 1 [ fc00:0:3:7:: ]
```

The topology change reaches the platform through BMP, the TE agent finds that `h1`'s path is no longer valid, computes the best path left without `xrd06` (`xrd01 > xrd02 > xrd03 > xrd04 > xrd07`), and pushes it to the Linux agent, which replaces the route. Nothing on `h1` asked again. Bring the link back with `no shutdown` and `commit`.

### If it does not work

| What you see | Why, and what to do |
| --- | --- |
| The agent's log shows `OUT_OF_POLICY` | The intent template is not in `--intent-templates`, or an address is outside `fc00::/16`. Run `gen-dev-config.sh --force` again and recreate the platform, registry and TE agent |
| The agent's log shows that the source has no router, or `NO_PATH` | The host's network is not in the topology: check `topology show prefixes` and the routers' BMP sessions |
| The agent cannot connect | Check `$AGENT`: the TE agent must be on `mgmt7` (the override file) |
| `ping` fails once the route is installed | Check `h2`'s IPv6 default route through `xrd07`, and that `show segment-routing srv6 sid` on `xrd07` lists its uN with the USD flavor, so it decapsulates |
| `cap` prints nothing anywhere | Check that the ping is still running (`docker exec h1 pgrep ping`) and that `ip netns list` shows the containers |

To clean up: `docker exec h1 pkill ping`, `docker exec h1 pkill -TERM -f ddte-agent-linux` (the agent removes its routes), `$COMPOSE down -v`, and `sudo containerlab destroy -t topology.yaml --cleanup` in the lab's folder.

**What changes next.** Here the TE agent still takes its topology from the platform, as in v0.1. With the Service Layer feed (roadmap item 1a), the TE agent reads the topology straight from `xrd05` and `xrd06`, and this section runs with no platform and no GoBMP. After roadmap item 20 package 6b, the host authenticates to the TE agent with a client certificate instead of the token. Roadmap item 7 then installs SR policies on `xrd01` and `xrd07` themselves.

## Troubleshooting

| What you see | Why, and what to do |
| --- | --- |
| `ddtectl: no path: OUT_OF_POLICY` | The host identity may use only the intent templates in the policy, and only between its allowed prefixes. Regenerate the policy with `--intent-templates` (compose) or set `policy.host.intent templates` (Helm). Also check `--source` and the destination are inside `--src` and `--dest` (default `fc00::/16`) |
| `permission denied` or `OUT_OF_POLICY` on `intent-template list`, `topology show` | You used the host token, or a certificate that is not an operator's. `topology` needs the operator token (`DDTE_OPS_TOKEN`); `intent-template` and `color` need the operator certificate |
| `set DDTE_CTL_TOKEN to your dev-mode token` | Export the token; ddtectl reads it only from the environment, never a flag |
| `... is not a loopback address; ... pass --allow-non-loopback` | Dev mode sends the token in clear text, so ddtectl refuses a remote address unless you say so. Use the published loopback ports, or the flag on a trusted network |
| `UNAVAILABLE` on `path request`, or `no path` right after start | The TE agent has not loaded the topology or the intent templates yet. Wait a few seconds and retry; it polls every 2 s |
| Platform restarting | Until the replay has created the bus stream it exits and restarts; it settles after the replay finishes. If it keeps restarting, read its log: `docker compose -f deploy/compose/compose.yaml logs platform` |
| `topology show` shows nothing | The replay has not run or has failed. `docker compose ... logs replay`. Run it again with `docker compose ... run --rm replay` |
| Compose: `variable is not set: run deploy/dev/gen-dev-config.sh first` | Run the script once; it makes `.env`, `policy.yaml` and `certs/` |
| The lab: `lwt encapsulation type not supported` or the preflight fails | The kernel has no seg6 support (Docker Desktop's, for example). Use a Linux machine; see `lab/README.md` |
| The lab: containers or networks left over after a failed run | `sudo containerlab destroy -t lab/e2e/topology.yaml --cleanup`, then `docker rm -f ddte-test-pg ddte-test-nats` |

## Where next

- `lab/datasets/srv6-labs-22/scenarios/README.md`: every TE scenario in plain terms; the DDTE HLD's "How DDTE turns a path into SIDs" gives the rules they test.
- `docs/hld.md`: the design overview; `docs/ddte-hld.md` and `docs/platform-hld.md` describe DDTE and the platform, with a component design per area in `docs/design/`.
- `lab/README.md`: the lab, the dataset generator, running on macOS.
- `deploy/`: images, compose and Helm in detail.
