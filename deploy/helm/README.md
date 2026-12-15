# deploy/helm

One Helm chart for the v0.1 stack, `dsdn/`. Dev mode only: static tokens and plaintext gRPC between the DSDN components. It runs each component as its own workload:

| Workload | Kind | Replicas | Notes |
| --- | --- | --- | --- |
| `<release>-nats` | StatefulSet | 1 | JetStream; mutual TLS |
| `<release>-postgres` | StatefulSet | 1 | Postgres with Apache AGE |
| `<release>-platform` | Deployment | 1 | Topology service, identity and policy, operator API. One replica: two against one database and one stream have not been tested |
| `<release>-wan-te` | Deployment | `wanTe.replicas` | Stateless; can run more than one |
| `<release>-replay-<revision>` | Job | | Publishes the dataset at install and at each upgrade; a repeat changes nothing. The platform exits until the replay has created the bus stream, so it is a plain Job, not a hook |
| `<release>-gobmp` | Deployment | 1 | Off by default; **untested** with DSDN |

## What the chart makes

No secret is in this repository or in `values.yaml`. At install the chart makes, and keeps across upgrades:

- the operator and host tokens and the database password, in the secret `<release>-tokens`;
- a policy file holding only the tokens' hashes, in the config map `<release>-policy`;
- a throwaway CA, a NATS server certificate and a client certificate, in `<release>-nats-tls`.

Because the chart reads the existing secrets to keep them, `helm template` shows new random values every time and `helm install --dry-run` cannot show what an upgrade keeps.

## Install

You need the images in the cluster. Build them (see `deploy/docker/Dockerfile`) and either push them to a registry and set `images.*`, or load them into a local cluster:

```sh
for c in dsdn-platform dsdn-wan-te dsdnctl; do
  docker build -f deploy/docker/Dockerfile --build-arg CMD=$c -t dsdn/${c#dsdn-}:dev .
done
docker build -f deploy/docker/Dockerfile --build-arg CMD=dsdn-replay --target replay -t dsdn/replay:dev .
docker tag dsdn/dsdnctl:dev dsdn/ctl:dev
kind load docker-image dsdn/platform:dev dsdn/wan-te:dev dsdn/replay:dev dsdn/ctl:dev   # kind only
```

Then:

```sh
helm install dsdn deploy/helm/dsdn --namespace dsdn --create-namespace --wait \
  --set dataset=srv6-labs-7-node
```

The notes the install prints say how to read the tokens and reach the platform. The dataset is `srv6-labs-5-node`, `srv6-labs-7-node`, `srv6-labs-7-node-parallel` or `srv6-labs-22`; for the 5-node lab also set `policy.host.sourcePrefixes={2001:db8:aa::/64}` and `policy.host.destinationPrefixes={2001:db8:bb::/64}`.

## Values

See `dsdn/values.yaml`; every value is commented. The ones you will use: `dataset`, `images.*`, `policy.host.*`, `wanTe.replicas`, `persistence.enabled`, `replay.enabled`, `gobmp.enabled`, `nats.allowPlainClients`.

## goBMP (live collection), untested

`--set gobmp.enabled=true --set replay.enabled=false --set nats.allowPlainClients=true`, then point your routers' BMP sessions at the node port (30500 by default). goBMP's README documents no NATS TLS option, which is why the chart can let plain clients in (lab only; the DSDN components keep using mutual TLS). Nothing here has tested goBMP with DSDN.

## Plain manifests

`helm template dsdn deploy/helm/dsdn` renders the chart as plain YAML if you prefer to apply it without Helm. The certificates and tokens it generates are different on every render, so render once and keep the result.

## The smoke test

`deploy/helm/smoke.sh` (`make helm-smoke`) builds the images, makes a kind cluster, installs the chart with the 5-node dataset, checks that low-delay gives `fc00:1:5::` and avoid-r2 gives `fc00:0:3:5::`, checks that an upgrade keeps the tokens, and deletes the cluster. CI runs it (`helm.yml`).
