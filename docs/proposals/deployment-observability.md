# Proposal: Deployment and observability

Status: scope only; compose stack and Helm chart exist (v0.1); the rest not started. Roadmap sub-project 13; target release: v1.0 for the `platform` and `agent-site` charts, high availability packaging and VictoriaMetrics; the rest later. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

The two deployable units from the HLD, which are the v1.0 part together with the high availability packaging (clustered NATS, replicated Postgres) and VictoriaMetrics in the `platform` chart: a `platform` Helm chart and an `agent-site` chart (also packaged as a container image or static binary with a systemd unit for sites without Kubernetes), an umbrella chart that installs both, OpenTelemetry tracing across the request path, and Grafana dashboards for the platform and agents.

## Depends on

WP0 container images. Can be built in small pieces as components land.

## Acceptance criteria

The v0.1 stack installs on a local Kubernetes cluster from the umbrella chart; a path request produces one trace across the API gateway, agent, computation and topology service; dashboards cover topology freshness, request latency, lease counts and errors.
