# DDTE design: High availability, scale and deployment

Part of the DDTE design. The [project HLD](../hld.md) sets the goals, principles, phasing and architecture this document works within, and lists the other component designs.

No DDTE component synchronizes computation state with a peer. Agents recover from the topology feed plus client replay, and the small amount of durable state lives in replicated Postgres. The design target is millions of endpoint sessions.

| Failure | Behavior |
| --- | --- |
| Transit link or node | Network fast reroute carries traffic; agents see the topology change, recompute affected path classes, and push replacements that endpoints apply make-before-break |
| Endpoint or headend | The agent marks its state stale and starts a cleanup timer; a reconnect inside the timer replays and restores without a path change; otherwise reservations are released |
| Agent | Clients move to the next agent in their list and replay; the restarted agent rebuilds from a snapshot plus replay, and clients rebalance back |
| Session loss with both sides alive | Handled as the two cases above; the data plane keeps the last programmed state throughout |
| Platform database | Postgres replication with automatic failover; agents reconnect and refresh, which re-requests anything lost in the replication window; after total storage loss, refreshes rebuild the ledger with priority arbitration |
| Bus | JetStream clustering; agents reload from a snapshot if they miss changes |
| Platform, bus or database unavailable | Agents in direct mode keep current topology from the routers and keep computing; operator attributes age out by their TTLs; agents on the platform feed keep their last graph and answer from it until the feed returns |
| Direct topology source lost | The source's elements are held for a hold-down; the other sources keep the graph current; with every source lost past the hold-down, the agent falls back to the platform feed |
| Prolonged control-plane outage | Endpoint state timeout: fall back to natural routing, or fail closed for profiles that require it |

**Scaling dimensions**

- **Endpoints** scale with agents, added per region. Path-class caching means computation grows with distinct classes, not sessions.
- **Reservations** scale with path classes, because endpoints account against class reservations rather than reserving individually.
- **The graph** scales with the network, because endpoints attach at the edge rather than as graph nodes.
- **History** scales in the bulk analytics store, outside the real-time path.

**Geographic distribution.** Agents and bus leaf nodes run per region, close to clients. Platform services run in an active-standby pair of clusters, with database replication between sites. The specific Postgres high-availability tooling is a deployment choice, not part of the core.

**Deployment and packaging.** Every component ships as a container image. In production, a central Kubernetes cluster (or an active-standby pair) runs the platform services, the database and the bus core, while app agents run as distributed instances: regional Kubernetes clusters, or containers on servers near their clients. There are two deployable units. The platform (topology service, identity and operator API, Postgres, NATS, the collectors with GoBMP as a stateful set, and VictoriaMetrics) installs from a `platform` Helm chart into the central cluster. An agent site (the app's agent replicas and the site's Envoy endpoint gateway) installs from an `agent-site` chart into a regional cluster, or runs as a container image or static binary under systemd on a server in a PoP, since many regional sites have no Kubernetes. An agent site reaches the platform over mTLS and, in direct mode, its route reflectors. An umbrella chart installs both into one cluster for labs and small deployments. Labs keep single commands: Docker Compose for the platform and an agent on one machine, `helm install` on kind, and `make e2e-lab` for the containerlab traffic lab. A developer needs Docker, plus containerlab to run router topologies. Running an agent on the router itself, as a hosted application, is a possible later option.
