# DDTE design: Observe and Plan

Part of the project's design. The [overview](../hld.md) sets the goals, principles, phasing and architecture this document works within, and lists the other component designs. It covers the platform ([platform HLD](../platform-hld.md)).

This document covers the Observe and Plan functions of OPEN in DDTE: the data collected beyond topology and where it goes, DDTE's own telemetry, how DDTE proves that traffic took the path it issued, and the analytics and what-if analysis that plan capacity. Topology collection is in [Topology and data collection](topology.md).

## Telemetry and demand collection

| Source | Protocol | Stage | Notes |
| --- | --- | --- | --- |
| Link and interface telemetry | gNMI streaming | v1.1 | Utilization, errors, measured delay; reference collector is Telegraf (gNMI input, NATS JetStream output), with gnmic as a gNMI-specific alternative |
| Traffic demand | IPFIX; vendor demand counters where available | v1.1 | Vendor counters are optional inputs. On IOS XR, per-locator forwarding counters per outgoing interface come from `Cisco-IOS-XR-fib-common-oper:cef-accounting` (`srv6locs`); with counters from every router, the Deterministic Demand Matrix method ([draft-williams-srv6ops-srv6-ddm](https://datatracker.ietf.org/doc/draft-williams-srv6ops-srv6-ddm/)) yields a demand matrix. See `docs/notes/srv6-traffic-accounting.md` |
| Path verification | SRv6 Path Tracing | v1.1 | Correlated by path ID |
| Host telemetry | Cilium Hubble, DDTE agents, SmartNIC statistics | v1.2 | Endpoints act as sensors as well as consumers |
| External attributes | REST APIs, MCP servers | v1.1 | Untrusted enrichers with provenance |
| Identity context | SPIFFE, Cisco ISE (pxGrid) | v1.1 and v2 | Feeds the identity and policy service |

**Real-time and bulk paths.** The real-time path carries topology changes, path-class invalidations and reservation events, and holds only current state. The bulk path carries time-series telemetry, flow records and history into a separate analytics store behind a storage interface, so other stores such as InfluxDB can be added. From v1.1 that is VictoriaMetrics (Apache 2.0), single-node by default with its cluster mode for scale, holding link and interface metrics, measured delay and aggregated traffic demand, with long-term retention. ClickHouse (Apache 2.0) joins in v2 with the analytics app, for raw flow records and path history. Keeping history out of the real-time path is what keeps real-time state small.

**Export.** DDTE emits OpenTelemetry metrics, logs and events. Splunk, Prometheus, Grafana and Elastic are exporters behind an OpenTelemetry Collector or a Kafka Connect sink, so no single analytics product shapes the core.

## Observability, verification and simulation

DDTE must be able to prove that traffic took the path it issued, because constraints such as sovereignty and secure path are compliance claims. The path ID on every result is the thread that ties requests, programming and measurements together.

**DDTE's own telemetry.** OpenTelemetry metrics, logs and traces, with one trace per request across gateway, agent, identity and bandwidth registry. Every policy decision, allow or deny, goes to the audit log.

**Path verification.** In order of preference:

1. SRv6 Path Tracing on routers that support it, correlated by path ID.
2. Endpoint probes stamped with the path ID, offered as an optional service in the style of MRC's probing.
3. IPFIX records with SRv6 fields where neither is available. In the v0.1 lab, packet capture on the lab nodes stands in for all three.

**Analytics app.** Path analytics tracks the ECMP path set between endpoint pairs, reports changes and measures per-path delay. Topology analytics tracks change rates and maintains the persistent topology view.

**What-if and digital twin.** Two tiers:

- **Simulation:** a topology snapshot, a demand matrix and the same solvers the apps use, run in memory to sweep failure scenarios or demand growth at full scale.
- **Emulation:** containerlab topologies (XRd, SONiC-VS, FRR) that validate southbound programming end to end. SONiC-VS lacks some programming channels, which matters only for emulation.

**Metering.** A cost-per-Gb constraint implies counting bytes per tenant or path class. Accounting hooks draw on demand telemetry and host telemetry; each app defines its own model as its use case and endpoint types require.

## Open questions

Design questions for this component. When one is decided, the text above changes to say the answer and the item is removed. Cross-cutting questions are in the [overview](../hld.md#open-questions).

- [ ] **IOS XR traffic accounting.** The model is `Cisco-IOS-XR-fib-common-oper:cef-accounting`, with per-locator counters per outgoing interface. Still to confirm with SR Eng before the v1.1 telemetry design: the release and configuration that enable it, whether a per-uSID view exists, streaming mode and minimum interval, and whether IOS XR also exposes the per-segment-list headend counters the DDM draft uses for SR Policies. Questions are listed in `docs/notes/srv6-traffic-accounting.md`.
