# Quickstart

This page walks through two ways to get DDTE running on the same 7-router network: as a simulation on your laptop, and on an Ubuntu host or VM with live XRd routers. Both use throwaway dev credentials: the registry and the TE agent serve mTLS with certificates from a local dev CA, and option 1's platform still takes static tokens over plaintext gRPC. Use them only in a lab or on a development machine.

| | Option 1: your laptop | Option 2: an XRd lab |
| --- | --- | --- |
| What runs | DDTE and the platform over a replayed copy of the network's topology data; no routers | DDTE alone over seven live XRd routers and two Linux hosts; no platform |
| What you see | The paths DDTE computes for each intent | The same paths carrying real traffic, and DDTE reacting to a link failure |
| Requirements | Docker with compose, openssl and Go, on macOS or Linux | A Linux host or VM that runs containerlab and XRd, with a seg6 kernel, plus option 1's needs |

## Contents

- [How DDTE fits together](#how-ddte-fits-together)
- [The network](#the-network)
  - [Intent templates](#intent-templates)
- [Option 1: on your laptop](#option-1-on-your-laptop)
  - [Build and deploy](#build-and-deploy)
  - [Identities](#identities)
  - [Operator actions](#operator-actions)
  - [Review DDTE's topology data](#review-ddtes-topology-data)
  - [Create the intent templates](#create-the-intent-templates)
  - [Ask for paths](#ask-for-paths)
  - [Clean up](#clean-up)
- [Option 2: an XRd lab with live traffic](#option-2-an-xrd-lab-with-live-traffic)
  - [Deploy the topology from SRv6-Labs](#deploy-the-topology-from-srv6-labs)
  - [Start DDTE on the routers' Service Layer](#start-ddte-on-the-routers-service-layer)
  - [Run the Linux agent on h1](#run-the-linux-agent-on-h1)
  - [Watch the packets in transit](#watch-the-packets-in-transit)
  - [Watch DDTE react](#watch-ddte-react)
  - [Lose the topology feed](#lose-the-topology-feed)
  - [Clean up](#clean-up-1)
- [Troubleshooting](#troubleshooting)
- [Where next](#where-next)

## How DDTE fits together

DDTE's TE agents compute paths against a topology, which they take from one of two feeds. In option 1 they take it from the platform, which builds it from BGP-LS messages on a NATS bus, published there by a replay collector from a recorded copy of the topology. In option 2 they read it straight from the IOS XR route reflectors through the Service Layer API, and no platform runs. The diagram shows option 1.

```
 dataset ──replay──▶ NATS ──▶ platform ◀──── ddtectl (operator: topology)
 (BGP-LS messages)           (topology,           ▲
                              identity,           │ topology feed
                              operator API)       │
                                  ▲          TE agent ◀──── ddtectl path request
                                  │               ▲              or the Linux agent on a host
                               Postgres             └── hosts ask for a path, get an instruction
```

- **Replay** (`ddte-replay`, option 1) publishes a recorded or generated BGP-LS dataset to NATS, the way GoBMP does from live routers. The platform builds the same graph either way.
- **Platform** (`ddte-platform`) turns those messages into a topology graph in Postgres and serves it. In option 2 the TE agent builds the graph itself from the routers' Service Layer, and the replay, NATS, the platform and its Postgres are not there.
- **Registry** (`ddte-registry`) holds the intent templates, the color map and the policy, and the TE agent watches it.
- **TE agent** (`ddte-te-agent`) answers path requests from endpoints with an SRv6 instruction, and pushes a replacement when the topology changes.
- **Endpoints** ask a TE agent for paths and program the answers: a host, a router headend or a gateway. The Linux agent (`ddte-agent-linux`) is the endpoint for a Linux host: it asks for paths and programs each answer as a route on the host.
- **`ddtectl`** is DDTE's command-line client, modeled after Kubernetes' kubectl. An operator uses it to display topology information and to manage intent templates and colors. It can also stand in for an endpoint: `ddtectl path request` asks a TE agent for one path and prints the answer, which is how you test DDTE without a host.

## The network

Both options use the same network: seven IS-IS routers with SRv6 uSID, `r01` to `r07`, and two hosts. Option 1 replays a generated copy of its topology; option 2 runs it as the srv6-labs [DDTE 7-node XRd lab](https://github.com/segmentrouting/srv6-labs/tree/main/2-use-case-topologies/ddte).

```
  Topology

                 r02--r03--r04
                /   \\   /    \
      h1 -- r01        X      r07 -- h2
                \    /  \\    /
                 \_r05__r06__/

```

| --- | --- |
| Routers | Router `N` is `r0N`, with the loopback `fc00:0:N::1` and the uSID locators `fc00:0:N::/48` (algorithm 0), `fc00:1:N::/48` (Flex-Algo 128) and `fc00:2:N::/48` (Flex-Algo 129). Every IGP metric is 1 |
| Links | X is two crossing links: `r02` to `r06` (two parallel links) and `r05` to `r04`. The links `r02`-`r06` (both), `r05`-`r04` and `r05`-`r06` have a delay of 50 us; the others, 10 us |
| Flex-Algo | 128 minimizes delay over every link; 129 uses the IGP metric and avoids `r05` |
| Hosts | `h1` behind `r01`, address `fc00:0:101:1::2`; `h2` behind `r07`, address `fc00:0:107:1::2`. A path request names addresses, never routers: DDTE finds the router that advertises the prefix containing each one |

### Intent templates

An **intent template** is a named intent: the conditions a path must meet. A host asks for a path by intent template name; a router headend asks by an SR Policy's color, which the registry's color map turns into an intent template. DDTE computes the answer against the topology. This quickstart asks for six paths from `h1` to `h2`:

| Intent template | What it asks for | How it is defined | Path | Carrier |
| --- | --- | --- | --- | --- |
| `plain` | Follow the routing protocol's shortest path | no options | One of three 3-hop routes (ECMP) | `fc00:0:7::` |
| `low-delay` | The lowest delay, computed by DDTE | `--cost 'link.delay_us'` | `r01 > r02 > r03 > r04 > r07` (40 us; the 3-hop routes are 70 us) | `fc00:0:3:7::` |
| `flex-128` | Flex-Algo 128, the routers' own lowest-delay plane | `--flex-algo 128` | The same route | `fc00:1:7::` |
| `avoid-r05` | Any path except through `r05` | `--node-filter '!(node.name in ["r05"])'` | `r01 > r02 > r06 > r07` | `fc00:0:2:7::` |
| `flex-129` | Flex-Algo 129, the routers' own plane without `r05` | `--flex-algo 129` | The same route | `fc00:2:7::` |
| `avoid-r06` | Any path except through `r06` | `--node-filter '!(node.name in ["r06"])'` | `r01 > r05 > r04 > r07` | `fc00:0:4:7::` |

The first intent simply shows a path that follows the routing protocol's shortest path. When the routers have an existing flex-algo plane an intent asks for, DDTE names it with one uSID (`fc00:1:7::`). When they do not, DDTE computes the shortest path to execute the intent. Read `fc00:0:3:7::` as a 32-bit block (`fc00:0`, algorithm 0) and then two 16-bit uSIDs: go to `r03` by its shortest path, then to `r07`. `fc00:1:7::` is the same idea in Flex-Algo 128's block (`fc00:1`).

The names are just labels. Setting them up takes two steps:

1. **The policy** decides which intent template names the endpoint may use. `gen-dev-config.sh` writes it; its default list is the six above. A request for a name not on the list fails with `OUT_OF_POLICY`.
2. **The intent template itself** is created by the operator with `ddtectl intent-template create`, for example `ddtectl intent-template create avoid-r05 --node-filter '!(node.name in ["r05"])'`. Option 1 creates all six in [Create the intent templates](#create-the-intent-templates).

## Option 1: on your laptop

DDTE runs in Docker Compose and replays a generated copy of the network's topology data, `lab/datasets/ddte-7-node`. You ask for a path, and DDTE computes it over the replayed topology and returns an SRv6 instruction.

**Requires:** Docker with compose, openssl, make, and Go 1.27.5 or newer (check `go version`). 

Install Go [from here](https://go.dev/doc/install) and put `/usr/local/go/bin` on your `PATH`. The first `make build` downloads Go modules from `proxy.golang.org`, so the machine needs internet access (or a `GOPROXY` that works for you).

### Build and deploy

```sh
git clone https://github.com/segmentrouting/ddte && cd ddte
make build
deploy/dev/gen-dev-config.sh          # dev secrets, certificates and the policy; its defaults are this network and the six intent templates
docker compose -f deploy/compose/compose.yaml up --build -d
```

The first build takes a few minutes. When it is up, `docker compose -f deploy/compose/compose.yaml ps -a` shows nats, postgres, registry-postgres, platform, registry and te-agent running. It will also show the topology replay container exited with status 0. The platform restarts a few times at first, until the replay has created the bus stream; that is normal.

Optional: to type `ddtectl` instead of `bin/ddtectl`, run `export PATH="$PWD/bin:$PATH"` (this shell only). The examples keep the `bin/` prefix.

### Identities

The `ddtectl` command line tool can operate from the perspective of the network owner or from the perspective of a client or endpoint that is consuming DDTE services. When you ran `gen-dev-config.sh`, it created credentials for the two identities:

| Identity | What it can do |
| --- | --- |
| Operator | Read the topology, and create and list intent templates and colors |
| Endpoint | Ask a TE agent for paths, using only the intent templates the policy allows |

The operator manages DDTE; an endpoint consumes it. In this quickstart the requesting endpoint is `h1`.

### Operator actions

Set `ddtectl` to use the operator's token (for the platform) and certificate (for the registry):

```sh
export DDTE_CTL_TOKEN=$(sed -n 's/^DDTE_OPS_TOKEN=//p' deploy/compose/.env)
export DDTE_CTL_TLS_CA=deploy/compose/certs/ca.pem DDTE_CTL_TLS_CERT=deploy/compose/certs/operator-client.pem DDTE_CTL_TLS_KEY=deploy/compose/certs/operator-client.key
```

### Review DDTE's topology data

```sh
bin/ddtectl topology show
```

Expected output (your sequence number will differ):
```
Topology sequence 181

ELEMENT                 COUNT
links                   40
nodes                   7
prefix advertisements   77
prefixes                57
```

`topology show` counts 7 nodes and 40 links: each of the ten links is counted once in each direction, for IPv4 and for IPv6.

`ddtectl topology show nodes`, `links` and `prefixes` list them, and `-o json` gives the full detail for scripts, for example `bin/ddtectl topology show nodes -o json`.

`ddtectl topology show links` lists each link once per direction and address family (the `AF` column, IPv4 or IPv6), with its IGP metric and delay; a link with no measured delay would show `-`, never `0us`.

To review the full list of `ddtectl` options use:
```sh
bin/ddtectl -h  
```

### Create the intent templates

```sh
bin/ddtectl intent-template create plain
bin/ddtectl intent-template create low-delay --cost 'link.delay_us'
bin/ddtectl intent-template create flex-128 --flex-algo 128
bin/ddtectl intent-template create avoid-r05 --node-filter '!(node.name in ["r05"])'
bin/ddtectl intent-template create flex-129 --flex-algo 129
bin/ddtectl intent-template create avoid-r06 --node-filter '!(node.name in ["r06"])'
bin/ddtectl intent-template list
```

**Note:** to delete an intent template or to see other ddtectl options:
```sh
bin/ddtectl intent-template delete <intent template name>
bin/ddtectl intent-template -h
```

### Ask for paths

Switch to the endpoint's certificate: you are now acting as `h1`. The TE agent maps the certificate to the endpoint in the policy, decides the request from its own copy of the policy, and computes the path.

```sh
export DDTE_CTL_TLS_CERT=deploy/compose/certs/endpoint-client.pem DDTE_CTL_TLS_KEY=deploy/compose/certs/endpoint-client.key
```

Request a path (from `h1` to `h2`)
```sh
bin/ddtectl path request fc00:0:107:1::2 --intent-template low-delay --source fc00:0:101:1::2
```
```
Destination prefix:  fc00:0:107:1::/64
Intent template:     low-delay
Path ID:             <path ID>
Instruction 1:       H_ENCAPS_RED
  Outer destination: fc00:0:3:7::
  Segments:          fc00:0:3:7::
  SRH:               none (a single carrier in the outer destination)
Metrics:             igp 4, hops 4, delay 40us
Lease:               <lease ID>, expires <time>
```

The lease is how long the answer holds; an endpoint agent renews it.

To compare the six intent templates, ask with each in turn and keep only the carrier:

```sh
for t in plain low-delay flex-128 avoid-r05 flex-129 avoid-r06; do
  echo "== $t"; bin/ddtectl path request fc00:0:107:1::2 --intent-template $t --source fc00:0:101:1::2 | grep 'Outer destination'
done
```

Each outer destination matches the carrier in the [intent template table](#intent-templates). The test suite checks the same six requests in CI against the same dataset.

### Clean up

```sh
docker compose -f deploy/compose/compose.yaml down -v     # stops everything and deletes the stored topology
```

The generated `.env`, `policy.yaml` and `certs/` in `deploy/compose/` are ignored by git. More in `deploy/compose/README.md`.

## Option 2: an XRd lab with live traffic

DDTE takes its topology straight from the lab's route reflectors, `r05` and `r06`, through the IOS XR Service Layer API. A Linux host asks the TE agent for paths, the Linux agent programs them as seg6 routes on the host, and the traffic crosses the routers on the computed paths. Nothing else runs: no platform, no bus and no GoBMP, only the TE agent and the registry with its database. The routers are transit only: DDTE programs nothing on them (XR headends are roadmap item 7).

**You need:**
- A Linux host or VM with:
  - containerlab installed
  - A Cisco XRd image. The XRd images are not redistributable; you need your own (`ios-xr/xrd-control-plane:25.4.2`).
  - Option 1's requirements (go, etc.), and `jq`
  - kernel with seg6 support (`lab/preflight.sh` checks it) so the `h1` and `h2` hosts can perform SRv6 encapsulate and decapsulate actions

In the lab, the routers' host-facing networks are passive IS-IS interfaces, so they reach BGP-LS. `r05` and `r06` serve the Service Layer API on port 57777 (the gRPC server `ddte-slapi`, with TLS), and their `lslib-server` feeds it the BGP-LS topology they hold. Their addresses on the lab's management network `mgmt7` are `172.20.7.205` and `172.20.7.206`. The containers are named `r01` to `r07`, `h1` and `h2`.

### Deploy the topology from SRv6-Labs

```sh
git clone https://github.com/segmentrouting/srv6-labs
cd srv6-labs/2-use-case-topologies/ddte
sudo containerlab deploy -t topology.yaml
```

The routers take a few minutes to boot. When `docker exec h1 ping -6 -c 3 fc00:0:107:1::2` succeeds, the lab is up.

### Start DDTE on the routers' Service Layer

In the `ddte` repository, build the commands and generate the configuration:

```sh
make build
deploy/dev/gen-dev-config.sh --force
```

The Compose file `deploy/compose/compose.service-layer.yaml` runs the registry, its database and a TE agent, with no platform. The TE agent must reach the routers' management addresses, and `h1` must reach the TE agent, whose port is published on loopback only. A small override file, kept outside the repository, therefore attaches the TE agent to `mgmt7`. It also turns on dev mode, so the TE agent can write its topology to a file for you to inspect:

```sh
cat > ~/ddte-sl-lab.yaml <<'YAML'
services:
  te-agent:
    networks: [default, lab]
    environment:
      DDTE_TE_AGENT_DEV: "true"
      DDTE_TE_AGENT_TOPOLOGY_DUMP: /tmp/topology.json
networks:
  lab:
    name: mgmt7
    external: true
YAML
```

Name the routers and give the TE agent their login, which is `cisco` / `cisco123` in this lab (see its README). The login stays in your shell's environment: Compose passes it to the TE agent, and no file holds it. The lab routers' certificates are self-signed, so the lab skips verifying them; the TE agent warns about that at startup.

```sh
export DDTE_SL_ROUTERS=r05=172.20.7.205:57777,r06=172.20.7.206:57777
export DDTE_SL_SKIP_VERIFY=true
export DDTE_TE_AGENT_SL_USERNAME=cisco DDTE_TE_AGENT_SL_PASSWORD=cisco123
```

Start the stack. `down -v` first clears anything an earlier run stored:

```sh
SL="docker compose -f deploy/compose/compose.service-layer.yaml -f $HOME/ddte-sl-lab.yaml"
$SL down -v
$SL up --build -d
```

1. **Check that the TE agent has the topology.** Within a few seconds its log shows each router connecting and sending its first dump, and the agent becoming ready:

   ```sh
   $SL logs te-agent
   ```
   ```
   ... msg="connected to a router" router.name=r05 ...
   ... msg="a router's first dump ended" router.name=r05 ...
   ... msg="ready: topology, templates and policy loaded" feed=service-layer ...
   ```

   The same two lines appear for `r06`. If a router's subscription fails, the [troubleshooting table](#troubleshooting) gives the common causes.

2. **Count what it holds.** `ddtectl topology show` reads the platform, which this option does not run, and a read-only topology view on the TE agent is roadmap item 29. Until then, in dev mode, `SIGUSR1` makes the TE agent write its topology to the file the override names. Copy it out and count the elements by kind:

   ```sh
   docker kill -s USR1 ddte-sl-te-agent-1
   docker cp ddte-sl-te-agent-1:/tmp/topology.json /tmp/agent.json
   jq -r '.elements[] | del(.layers) | keys[0]' /tmp/agent.json | sort | uniq -c
   ```
   ```
        40 link
         7 node
        59 prefix
        79 prefixAdvertisement
   ```

   Each of the ten links is counted once in each direction, for IPv4 and for IPv6. The live lab also advertises the hosts' IPv4 networks (`10.101.1.0/24`, `10.107.1.0/24`), which option 1's replayed copy leaves out, so it has two more prefixes and two more advertisements than option 1; the paths and carriers are the same. Fewer than 40 links means a link is down. The file's `serviceLayer` section gives each router's state.

3. **Create the intent templates, as the operator.** With no platform, the operator needs only the certificate, for the registry:

   ```sh
   export DDTE_CTL_TLS_CA=deploy/compose/certs/ca.pem DDTE_CTL_TLS_CERT=deploy/compose/certs/operator-client.pem DDTE_CTL_TLS_KEY=deploy/compose/certs/operator-client.key

   bin/ddtectl intent-template create plain
   bin/ddtectl intent-template create low-delay --cost 'link.delay_us'
   bin/ddtectl intent-template create flex-128 --flex-algo 128
   bin/ddtectl intent-template create avoid-r05 --node-filter '!(node.name in ["r05"])'
   bin/ddtectl intent-template create flex-129 --flex-algo 129
   bin/ddtectl intent-template create avoid-r06 --node-filter '!(node.name in ["r06"])'
   bin/ddtectl intent-template list
   ```

### Run the Linux agent on h1

The Linux agent (`ddte-agent-linux`) is the endpoint on `h1`. It reads the routes it should keep installed from a file, opens an mTLS session to the TE agent, asks for a path for each route, and programs each answer as a seg6 route in `h1`'s kernel. It keeps the session open: it renews the lease, and when the TE agent pushes a replacement path, it swaps the route.

1. **Check that the TE agent answers the endpoint.** Before involving `h1`, ask as the endpoint with `ddtectl`, as in option 1. This catches a missing intent template or a policy problem before the Linux agent runs:

   ```sh
   export DDTE_CTL_TLS_CERT=deploy/compose/certs/endpoint-client.pem DDTE_CTL_TLS_KEY=deploy/compose/certs/endpoint-client.key
   bin/ddtectl path request fc00:0:107:1::2 --intent-template plain --source fc00:0:101:1::2
   ```

   The outer destination must be `fc00:0:7::`. `unknown intent template` means the intent templates are not in the registry: switch back to the operator certificate and run step 3 of the previous section again (a `down -v` deletes them).

2. **Build** the Linux agent for the Alpine `h1` container:

   ```sh
   CGO_ENABLED=0 go build -o bin/ddte-agent-linux ./cmd/ddte-agent-linux
   ```

3. **Copy the agent and the endpoint's credentials into h1.** `ca.pem` lets the agent verify the TE agent's certificate; `endpoint-client.pem` and `endpoint-client.key` are `h1`'s own certificate and key, which the TE agent maps to the endpoint identity in the policy:

   ```sh
   docker cp bin/ddte-agent-linux h1:/usr/local/bin/
   docker exec h1 mkdir -p /certs
   for f in ca.pem endpoint-client.pem endpoint-client.key; do docker cp deploy/compose/certs/$f h1:/certs/; done
   ```

4. **Let h1 reach the TE agent by name.** The TE agent's certificate is issued for the name `te-agent`, and the agent checks the name it dials against the certificate, so `h1` must dial `te-agent`, not an address. Point the name at the TE agent's address on `mgmt7`:

   ```sh
   AGENT_IP=$(docker inspect -f '{{(index .NetworkSettings.Networks "mgmt7").IPAddress}}' ddte-sl-te-agent-1)
   docker exec h1 sh -c "grep -v ' te-agent$' /etc/hosts > /tmp/hosts; cat /tmp/hosts > /etc/hosts; echo '$AGENT_IP te-agent' >> /etc/hosts"
   ```

5. **Write the routes file.** One route: a path to `h2`'s address with the `plain` intent template, programmed on `h1`'s lab interface `eth1`, from `h1`'s own address. Write it on this machine and copy it into `h1`:

   ```sh
   cat > /tmp/routes.yaml <<'YAML'
   routes:
     - name: to-h2                  # a label, used in the agent's log
       address: fc00:0:107:1::2     # the destination: h2
       intent_template: plain       # which intent template to ask for
       interface: eth1              # where to program the route
       source: fc00:0:101:1::2      # h1's address, which DDTE uses to find h1's router
   YAML
   docker cp /tmp/routes.yaml h1:/routes.yaml
   ```

6. **Start the agent with the `plain` intent template.** `start_agent` runs the Linux agent in the background inside `h1`: it dials `te-agent:8444` with the credentials from step 3, reads the routes file from step 5, declares `h1`'s address, and writes its log to `/agent.log`. The agent then asks the TE agent for a path to `h2` with the intent template in the routes file, `plain`, and programs the answer:

   ```sh
   start_agent() {
     docker exec -d h1 sh -c \
       "exec ddte-agent-linux -agents te-agent:8444 -tls-ca /certs/ca.pem -tls-cert /certs/endpoint-client.pem -tls-key /certs/endpoint-client.key -routes-file /routes.yaml -source-addresses fc00:0:101:1::2 -endpoint-name h1 >/agent.log 2>&1"
   }
   start_agent; sleep 3
   docker exec h1 cat /agent.log
   docker exec h1 ip -6 route show proto 201
   ```

   The log shows `session open` and then `path installed` for `to-h2`. The route is for the destination prefix the TE agent answered with, `h2`'s network, and `proto 201` marks it as the agent's:

   ```
   fc00:0:107:1::/64  encap seg6 mode encap.red segs 1 [ fc00:0:7:: ] dev eth1 ...
   ```

   A `path refused` line in the log gives the reason; the troubleshooting table below lists the common ones.

7. **Switch the route to another intent template.** The Linux agent asks for the intent template named in its routes file, so switching means changing the file and restarting the agent. `use_template <name>` does that: it writes the new name into the routes file, copies it into `h1`, stops the agent (which removes its route as it stops), starts it again, and shows the new route. For example, to switch to `low-delay`:

   ```sh
   use_template() {
     sed -i "s/intent_template: .*/intent_template: $1/" /tmp/routes.yaml
     docker cp /tmp/routes.yaml h1:/routes.yaml
     docker exec h1 pkill -TERM -f ddte-agent-linux
     sleep 1; start_agent; sleep 3
     docker exec h1 ip -6 route show proto 201
   }
   use_template low-delay
   ```
   ```
   fc00:0:107:1::/64  encap seg6 mode encap.red segs 1 [ fc00:0:3:7:: ] dev eth1 ...
   ```

   Any of the six names in the [intent template table](#intent-templates) works; the next section uses each in turn.

### Watch the packets in transit

Switch the route back to `plain` (`use_template plain`), then start a ping running from `h1`:

```sh
docker exec -d h1 ping -6 fc00:0:107:1::2 -I fc00:0:101:1::2
```

Run a simple tcpdump on `r01` to capture packets in transit:
```sh
docker exec -it r01 tcpdump -lni any -c 4 'ip6 proto 41' 
```
You should see packets with an outer destination address of `fc00:0:7::`

Run a packet capture across all routers in the topology:
```sh
cap() { echo "== $1"; sudo ip netns exec "$1" timeout 3 tcpdump -lni any -c 4 'ip6 proto 41' 2>/dev/null; }
cap h1          # leaving the host: the outer destination is the carrier
for r in r02 r03 r04 r05 r06; do cap $r; done
```

With `plain`, the routers hash the ping onto one of the three equal-cost routes, and the routers on it show packets to `fc00:0:7::`. Now try each intent template and capture again:

```sh
use_template low-delay      # segs 1 [ fc00:0:3:7:: ]
for r in r02 r03 r04 r05 r06; do cap $r; done
```

| Intent template | Encapsulated packets seen on | Nothing seen on |
| --- | --- | --- |
| `low-delay` | `r02` (`fc00:0:3:7::`), `r03` (`fc00:0:3:7::` in, `fc00:0:7::` out), `r04` (`fc00:0:7::`) | `r05`, `r06` |
| `flex-128` | `r02`, `r03`, `r04`, all `fc00:1:7::` | `r05`, `r06` |
| `avoid-r05` | `r02` (`fc00:0:2:7::` in, `fc00:0:7::` out), `r06` (`fc00:0:7::`) | `r03`, `r04`, `r05` |
| `flex-129` | `r02`, `r06`, all `fc00:2:7::` | `r03`, `r04`, `r05` |
| `avoid-r06` | `r05` (`fc00:0:4:7::`), `r04` (`fc00:0:4:7::` in, `fc00:0:7::` out) | `r02`, `r03`, `r06` |

Where a carrier changes inside a router, that router's uN was the active uSID: it consumed it and shifted the next one into place. `r07` decapsulates on its own uN and hands the inner packet to `h2`.

### Watch DDTE react

DDTE keeps a path's intent as the network changes. With `low-delay` in place, `h1`'s route uses `fc00:0:3:7::`: the 40 us route through `r03` and `r04`. Shut the `r03` to `r04` link and watch the route change, with the Linux agent's log running in a second terminal:

```sh
docker exec h1 tail -f /agent.log             # second terminal
```
```sh
use_template low-delay                        # segs 1 [ fc00:0:3:7:: ]
docker exec -it r03 /pkg/bin/xr_cli.sh        # then: configure / interface GigabitEthernet0/0/0/1 / shutdown / commit / end
docker exec h1 ip -6 route show proto 201     # within seconds: segs 1 [ fc00:0:7:: ]
```

`r05` and `r06` send the link's withdrawal to the TE agent over the Service Layer, and the TE agent recomputes every path that used the link. The old carrier would still deliver, but by going to `r03` and back through `r02`, about 90 us. The best paths left are the three 3-hop routes at 70 us, which are exactly the routers' own shortest paths, so the lowest-delay answer is now natural routing, one uSID: `fc00:0:7::`. The TE agent pushes it to the Linux agent, which replaces the route; nothing on `h1` asked again. The second terminal shows one new `path installed` line.

Bring the link back with `no shutdown` and `commit`. The 40 us route is available again, and the TE agent moves `h1` back to `fc00:0:3:7::`.

### Lose the topology feed

The TE agent follows the topology as long as one route reflector serves it. If both stop, it keeps the last topology and every path it has handed out, instead of withdrawing them: losing the feed says nothing about the network itself.

On `r05`, remove the Service Layer server: `docker exec -it r05 /pkg/bin/xr_cli.sh`, then `configure` / `grpc` / `no server ddte-slapi` / `commit` / `end`. The TE agent's log shows `r05` lost, and after the 30-second hold-down its elements go; `r06` still holds them all, so nothing changes for `h1`. Do the same on `r06`. When its hold-down passes, the log shows:

```
... level=WARN msg="no topology source is live: the topology is frozen as it is, with nothing removed and no path recomputed, until a router returns" ...
```

`h1` keeps its route, and its traffic still flows. A new request, with the endpoint certificate from the previous section, is refused until a router returns:

```sh
bin/ddtectl path request fc00:0:107:1::2 --intent-template avoid-r05 --source fc00:0:101:1::2
```
```
ddtectl: request path: rpc error: code = Unavailable desc = the agent is not ready: no topology source; frozen since <time>
```

Put the server back on both routers: the `server ddte-slapi` block from the lab's `config/r05.cfg` and `config/r06.cfg`. The first router back ends the freeze (`a topology source is live again`), and if the network changed in the meantime, only the paths the change affected are replaced. Reconnecting can take up to a minute, because the TE agent's retries back off to once a minute.

### Clean up

`docker exec h1 pkill ping`, `docker exec h1 pkill -TERM -f ddte-agent-linux` (the agent removes its routes), `$SL down -v`, and `sudo containerlab destroy -t topology.yaml --cleanup` in the lab's folder.

**What changes next.** Roadmap item 7 installs SR policies on `r01` and `r07` themselves, so the routers become DDTE's headends. Roadmap item 24 gives the TE agent a recorded feed, which reads a Service Layer capture from a file.

## Troubleshooting

| What you see | Why, and what to do |
| --- | --- |
| `OUT_OF_POLICY` on `path request`, or in the Linux agent's log | The intent template is not in the policy, or an address is outside the policy's prefixes (default `fc00::/16`). Run `gen-dev-config.sh --force` with the right `--intent-templates`, then recreate the platform, registry and TE agent (`up -d --force-recreate platform registry te-agent`; in option 2, `$SL up -d --force-recreate registry te-agent`) |
| `permission denied` or `OUT_OF_POLICY` on `topology show` or `intent-template` | You used the endpoint's certificate, or another certificate that is not the operator's. `topology` needs the operator token; `intent-template` and `color` need the operator certificate |
| `set DDTE_CTL_TOKEN to your dev-mode token` | Export the token: `ddtectl` reads it only from the environment, never a flag |
| `... is not a loopback address; ... pass --allow-non-loopback` | Dev mode sends the token in clear text, so `ddtectl` refuses a remote address unless you say so. Use the published loopback ports, or the flag on a trusted network |
| `UNAVAILABLE` on `path request`, or `no path` right after start | The TE agent has not loaded the topology or the intent templates yet. Wait a few seconds and retry |
| Compose: `variable is not set: run deploy/dev/gen-dev-config.sh first` | Run the script once; it makes `.env`, `policy.yaml` and `certs/` |
| Option 1: the platform keeps restarting, or `topology show` shows nothing | The replay has not created the bus stream or has failed: `docker compose -f deploy/compose/compose.yaml logs replay`, and run it again with `docker compose -f deploy/compose/compose.yaml run --rm replay` |
| Option 2: `a router's subscription failed` in the TE agent's log | `connection refused`: the router has no `ddte-slapi` server (`show running-config grpc` on `r05` and `r06`). A timeout: the TE agent is not on `mgmt7` (the override file), or `DDTE_SL_ROUTERS` has the wrong addresses. A login error: check `DDTE_TE_AGENT_SL_USERNAME` and `DDTE_TE_AGENT_SL_PASSWORD`. A certificate error: set `DDTE_SL_SKIP_VERIFY=true` for the lab's self-signed certificates. After a fix, `$SL up -d --force-recreate te-agent` |
| Option 2: `the agent is not ready: no topology source; frozen since ...` | Neither route reflector serves the Service Layer: the TE agent keeps the paths it handed out and refuses new ones. Restore `server ddte-slapi` on `r05` or `r06` |
| Option 2: the Linux agent's log shows that the source has no router, or `NO_PATH` | A host network is not in the topology: dump it (step 2 of [Start DDTE](#start-ddte-on-the-routers-service-layer)) and check for the hosts' networks with `grep -E 'fc00:0:10[17]:1::' /tmp/agent.json` |
| `unknown intent template` from `path request`, or `path refused ... unknown intent template` in the Linux agent's log | The intent template was never created in this registry, or a `down -v` deleted it. Create the intent templates again with the operator certificate (`intent-template list` shows what exists) |
| Option 2: the Linux agent cannot connect | The TE agent must be on `mgmt7` (the override file), and `te-agent` in `h1`'s `/etc/hosts` must be its address there. A certificate error naming another address means the agent was given an IP instead of `te-agent` |
| Option 2: `ping` fails once the route is installed | Check `h2`'s IPv6 default route through `r07`, and that `show segment-routing srv6 sid` on `r07` lists its uN with the USD flavor, so it decapsulates |
| Option 2: `cap` prints nothing anywhere | Check that the ping is still running (`docker exec h1 pgrep ping`) and that `ip netns list` shows the containers |

## Where next

- `deploy/helm/README.md`: the same stack on Kubernetes with Helm.
- `lab/e2e/README.md`: the traffic test CI runs on every pull request, with Linux routers in containerlab.
- `lab/datasets/srv6-labs-22/scenarios/README.md`: the full set of TE scenarios on a larger, recorded network; the DDTE HLD's "How DDTE turns a path into SIDs" gives the rules they test.
- `docs/hld.md`: the design overview; `docs/ddte-hld.md` and `docs/platform-hld.md` describe DDTE and the platform, with a component design per area in `docs/design/`.
- `deploy/`: images, Compose and Helm in detail.
