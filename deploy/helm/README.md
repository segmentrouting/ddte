# deploy/helm

One Helm chart for the stack, `ddte/`. The registry and the TE agent's Endpoint API serve mTLS; the platform is still dev mode (static tokens, plaintext gRPC), and the TE agent warns about that at startup. It runs each component as its own workload:

| Workload | Kind | Replicas | Notes |
| --- | --- | --- | --- |
| `<release>-nats` | StatefulSet | 1 | JetStream; mutual TLS |
| `<release>-postgres` | StatefulSet | 1 | The platform's Postgres, on the Apache AGE image (v0.1 writes plain tables; the graph is v1.0) |
| `<release>-registry-postgres` | StatefulSet | 1 | The registry's own plain Postgres (not the AGE image), pinned by digest; the registry depends on it and on nothing else (`-platform` is optional) |
| `<release>-platform` | Deployment | 1 | Topology service, identity and policy, operator API. One replica: two against one database and one stream have not been tested |
| `<release>-te-agent` | Deployment | `teAgent.replicas` | Stateless; can run more than one |
| `<release>-replay-<revision>` | Job | | Publishes the dataset at install and at each upgrade; a repeat changes nothing. The platform exits until the replay has created the bus stream, so it is a plain Job, not a hook |
| `<release>-gobmp` | Deployment | 1 | Off by default; connects to NATS over mutual TLS with its own certificate |

## What the chart makes

No secret is in this repository or in `values.yaml`. At install the chart makes, and keeps across upgrades:

- the operator and endpoint tokens and the two database passwords (the platform's and the registry's), in the secret `<release>-tokens`;
- a policy file holding only the tokens' hashes and the certificate identities of the TE agent, the operator and the endpoint, in the config map `<release>-policy`;
- the mTLS certificates: a server certificate for the registry, client certificates for the TE agent (toward the registry), an operator and an endpoint, and a server certificate for the TE agent's Endpoint API, from a throwaway dev CA, in the secrets `<release>-registry-tls`, `-agent-tls`, `-operator-tls`, `-agent-server-tls` and `-endpoint-tls` (laid out as cert-manager lays out a Certificate). The registry and the TE agent take each caller's identity from its certificate and the policy, and the TE agent decides from the policy it gets from the registry, keeping a copy on its `emptyDir`. To use your own PKI or cert-manager, name the five secrets in `tls.existingSecrets` (all five or none); the chart then makes no certificates, and `policy.agent.certificates`, `policy.operator.certificates` and `policy.endpoint.certificates` must name your certificates' identities. The chart's dev client certificates are identified by subject (`CN=ddte-te-agent`, `CN=ddte-operator`, `CN=ddte-endpoint`), because Helm's certificate functions cannot add a URI name; the Compose stack's use SPIFFE-form URI names;
- a throwaway CA, a NATS server certificate and a client certificate, in `<release>-nats-tls`.

Because the chart reads the existing secrets to keep them, `helm template` shows new random values every time and `helm install --dry-run` cannot show what an upgrade keeps.

## Install

You need the images in the cluster. Build them (see `deploy/docker/Dockerfile`) and either push them to a registry and set `images.*`, or load them into a local cluster:

```sh
for c in ddte-platform ddte-registry ddte-te-agent ddtectl; do
  docker build -f deploy/docker/Dockerfile --build-arg CMD=$c -t ddte/${c#ddte-}:dev .
done
docker build -f deploy/docker/Dockerfile --build-arg CMD=ddte-replay --target replay -t ddte/replay:dev .
docker tag ddte/ddtectl:dev ddte/ctl:dev
kind load docker-image ddte/platform:dev ddte/registry:dev ddte/te-agent:dev ddte/replay:dev ddte/ctl:dev   # kind only
```

Then:

```sh
helm install ddte deploy/helm/ddte --namespace ddte --create-namespace --wait \
  --set dataset=srv6-labs-7-node
```

The notes the install prints say how to read the tokens and reach the platform. The dataset is `srv6-labs-5-node`, `srv6-labs-7-node`, `srv6-labs-7-node-parallel` or `srv6-labs-22`; for the 5-node lab also set `policy.endpoint.sourcePrefixes={2001:db8:aa::/64}` and `policy.endpoint.destinationPrefixes={2001:db8:bb::/64}`.

## Values

See `ddte/values.yaml`; every value is commented. The ones you will use: `dataset`, `images.*`, `policy.endpoint.*`, `platform.enabled`, `serviceLayer.*`, `teAgent.replicas`, `persistence.enabled`, `replay.enabled`, `gobmp.enabled`.

## Without the platform

`--set platform.enabled=false` leaves out the platform, NATS, the platform's database, goBMP and the replay job. What is left is the registry with its database and the TE agent, whose topology comes from the routers' Service Layer, so `serviceLayer.routers` is required (the chart refuses to render without it). The agent and the registry are started with no `-platform`.

```yaml
# values-service-layer.yaml
platform:
  enabled: false
serviceLayer:
  routers:
    - {name: r05, address: "192.0.2.5:57777"}
    - {name: r06, address: "192.0.2.6:57777", loginSecret: r06-login}   # its own login
  login:
    existingSecret: routers-login      # keys username and password, for the routers without their own
  tls:
    caSecret: routers-ca               # ca.crt, to verify the routers
```

The routers' login is never in the chart's values: make the Secrets yourself (`kubectl create secret generic routers-login --from-literal=username=... --from-literal=password=...`), and the chart passes them to the agent as environment variables from `secretKeyRef`. `serviceLayer.tls.insecure` (plaintext, for a stand-in) is refused together with a login. Also set: `serviceLayer.holdDown` (30s), `serviceLayer.resubscribe` (15m), `serviceLayer.keepalive`, `serviceLayer.tls.clientCert`, `serviceLayer.tls.skipVerify` (labs only), and a router's `domain` to override its domain ID. `deploy/helm/check-service-layer.sh` renders the chart this way and checks it (CI runs it).

## goBMP (live collection)

`--set gobmp.enabled=true --set replay.enabled=false` (never both: the replay job creates the `goBMP` stream with the subject `gobmp.>`, which goBMP cannot add its own subjects to, so it exits at start), then point your routers' BMP sessions at the node port (30500 by default). goBMP connects to NATS over mutual TLS with its own certificate (the `<release>-gobmp-tls` secret, which only its pod mounts). NATS maps each certificate's subject to a user (`templates/nats-config.yaml`): the DDTE components share `CN=ddte-client`, and the goBMP user may publish under `gobmp.>` and call the JetStream create, info and update APIs on the `goBMP` stream, and may subscribe only to its reply inbox. A client with no certificate, or an unlisted one, is refused. The image is pinned by digest (`images.gobmp`); see "goBMP image" in the compose README for the record and how to change it. The platform creates the `goBMP` stream with limits retention before goBMP does (see the compose README). The smoke test installs the chart with goBMP on and checks that it connects, that a client without a certificate is refused and that goBMP's certificate is limited as above. Upgrading a release made before this change replaces the NATS certificates (the chart cannot sign a new one without the CA key it does not keep), so restart the workloads after the upgrade: `kubectl rollout restart deployment,statefulset -n <namespace>`.

## Plain manifests

`helm template ddte deploy/helm/ddte` renders the chart as plain YAML if you prefer to apply it without Helm. The certificates and tokens it generates are different on every render, so render once and keep the result.

## The smoke test

`deploy/helm/smoke.sh` (`make helm-smoke`) builds the images, makes a kind cluster, installs the chart with the 5-node dataset, checks that low-delay gives `fc00:1:5::` and avoid-r2 gives `fc00:0:3:5::`, checks that an upgrade keeps the tokens, and deletes the cluster. CI runs it (`helm.yml`).
