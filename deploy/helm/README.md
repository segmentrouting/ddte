# deploy/helm

One Helm chart for the v0.1 stack, `ddte/`. Dev mode only: static tokens and plaintext gRPC between the DDTE components. It runs each component as its own workload:

| Workload | Kind | Replicas | Notes |
| --- | --- | --- | --- |
| `<release>-nats` | StatefulSet | 1 | JetStream; mutual TLS |
| `<release>-postgres` | StatefulSet | 1 | Postgres on the Apache AGE image (v0.1 writes plain tables; the graph is v1.0) |
| `<release>-platform` | Deployment | 1 | Topology service, identity and policy, operator API. One replica: two against one database and one stream have not been tested |
| `<release>-te-agent` | Deployment | `teAgent.replicas` | Stateless; can run more than one |
| `<release>-replay-<revision>` | Job | | Publishes the dataset at install and at each upgrade; a repeat changes nothing. The platform exits until the replay has created the bus stream, so it is a plain Job, not a hook |
| `<release>-gobmp` | Deployment | 1 | Off by default; enabling it lets NATS accept clients without a certificate |

## What the chart makes

No secret is in this repository or in `values.yaml`. At install the chart makes, and keeps across upgrades:

- the operator and host tokens and the database password, in the secret `<release>-tokens`;
- a policy file holding only the tokens' hashes, in the config map `<release>-policy`;
- a throwaway CA, a NATS server certificate and a client certificate, in `<release>-nats-tls`.

Because the chart reads the existing secrets to keep them, `helm template` shows new random values every time and `helm install --dry-run` cannot show what an upgrade keeps.

## Install

You need the images in the cluster. Build them (see `deploy/docker/Dockerfile`) and either push them to a registry and set `images.*`, or load them into a local cluster:

```sh
for c in ddte-platform ddte-te-agent ddtectl; do
  docker build -f deploy/docker/Dockerfile --build-arg CMD=$c -t ddte/${c#ddte-}:dev .
done
docker build -f deploy/docker/Dockerfile --build-arg CMD=ddte-replay --target replay -t ddte/replay:dev .
docker tag ddte/ddtectl:dev ddte/ctl:dev
kind load docker-image ddte/platform:dev ddte/te-agent:dev ddte/replay:dev ddte/ctl:dev   # kind only
```

Then:

```sh
helm install ddte deploy/helm/ddte --namespace ddte --create-namespace --wait \
  --set dataset=srv6-labs-7-node
```

The notes the install prints say how to read the tokens and reach the platform. The dataset is `srv6-labs-5-node`, `srv6-labs-7-node`, `srv6-labs-7-node-parallel` or `srv6-labs-22`; for the 5-node lab also set `policy.host.sourcePrefixes={2001:db8:aa::/64}` and `policy.host.destinationPrefixes={2001:db8:bb::/64}`.

## Values

See `ddte/values.yaml`; every value is commented. The ones you will use: `dataset`, `images.*`, `policy.host.*`, `teAgent.replicas`, `persistence.enabled`, `replay.enabled`, `gobmp.enabled`, `nats.allowPlainClients`.

## goBMP (live collection)

`--set gobmp.enabled=true --set replay.enabled=false`, then point your routers' BMP sessions at the node port (30500 by default). goBMP has no NATS TLS option yet, so enabling it also makes NATS accept clients without a certificate (the same as `nats.allowPlainClients=true`; the DDTE components keep using mutual TLS). The platform creates the `goBMP` stream with limits retention before goBMP does (see the compose README). The chart has not been installed with goBMP in a cluster; the v0.1 live lab test used the compose stack (`docs/handoffs/v0.1.md`).

## Plain manifests

`helm template ddte deploy/helm/ddte` renders the chart as plain YAML if you prefer to apply it without Helm. The certificates and tokens it generates are different on every render, so render once and keep the result.

## The smoke test

`deploy/helm/smoke.sh` (`make helm-smoke`) builds the images, makes a kind cluster, installs the chart with the 5-node dataset, checks that low-delay gives `fc00:1:5::` and avoid-r2 gives `fc00:0:3:5::`, checks that an upgrade keeps the tokens, and deletes the cluster. CI runs it (`helm.yml`).
