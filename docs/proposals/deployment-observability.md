# Proposal: Deployment and observability

Status: in progress; the Compose stack and Helm chart exist, with `ddte-registry` on its own Postgres (item 20) and mTLS for the registry and the TE agent; the three charts, high availability packaging and the rest are not started. Roadmap item 13; target release: v1.0 for the `ddte-registry`, `agent-site` and `platform` charts, and high availability packaging, with VictoriaMetrics joining the `platform` chart with telemetry in v1.1; the rest later. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

The three deployable units from `docs/design/deployment.md`: a `ddte-registry` chart (the registry and its Postgres, for DDTE), an `agent-site` chart, and a `platform` chart (the topology service, NATS, GoBMP as a stateful set, VictoriaMetrics), which is optional for DDTE. The v1.0 part is the three charts with high availability packaging (clustered NATS, replicated Postgres); VictoriaMetrics joins the `platform` chart with telemetry (item 4, v1.1). The `agent-site` chart (also packaged as a container image or static binary with a systemd unit for sites without Kubernetes), an umbrella chart that installs them together, OpenTelemetry tracing across the request path, and Grafana dashboards for the platform and agents.

## Depends on

WP0 container images. Can be built in small pieces as components land.

## Acceptance criteria

The v0.1 stack installs on a local Kubernetes cluster from the umbrella chart; a path request produces one trace across the API gateway, agent, computation and topology service; dashboards cover topology freshness, request latency, lease counts and errors.
