# Proposal: IS-IS LSDB over gNMI (a TE agent feed for other vendors)

Status: scope only. Roadmap item 1b; target release: v1.1. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

A TE agent feed for networks whose route reflectors do not offer the Service Layer API: the routers' own IS-IS link-state database, streamed with gnmic beside the agent and normalized by an IS-IS adapter the agent embeds. It is not a central feed. It works where BGP-LS is not deployed, including FRR/Linux labs. Subscriptions go to one or two Level 1-2 routers per Level 1 area, which together hold every level's database; in srv6-labs-22 that is xrd15 and xrd16. The YANG model is OpenConfig where it covers SRv6 locators and uN SIDs, End.X sub-TLVs with the B flag, Flex-Algo definitions, application-specific link attributes and node MSD; otherwise the vendor's native IS-IS operational model. The work starts with a capture from each vendor, because each vendor's coverage of SRv6 locators, SIDs and delay is confirmed from a capture before its mapping is written.

## Depends on

Item 1a, which is done: the agent's feed interface (`internal/teagent/feed`, `TopologyBuilder`), the shared source tracking (`internal/topology/sources`, with its hold-down and the fail-static option `KeepLast`), the normalizer in `internal/topology/normalize`, and the Service Layer feed in `internal/teagent/slfeed`, which is the pattern to follow: one worker per source, one goroutine that owns the decoder and the sink, an injected clock, and `feed.Detailer` and `feed.Freezer` for readiness. It can reuse `internal/topology/parity` and `lab/tools/topocompare` for the element-for-element comparison, the dump (`--topology-dump`) to read the agent's graph, and `internal/slapi/slapitest` as the model of a fake server. The captures and the mapping note can be done first.

## Acceptance criteria

A gnmic capture with one link flap is committed under `lab/datasets/srv6-labs-22/gnmi/`. `docs/notes/isis-lsdb-mapping.md` sets out the mapping in the style of the Jalapeno note, including which gnmic output format carries deletes. The adapter builds links only from IS neighbor entries both ends report, handles LAN pseudonodes, merges the same LSP from several subscriptions by sequence number, and treats purges and expiry as deletes. A configured domain ID per IS-IS instance gives Node keys identical to the Service Layer and BMP feeds. A TE agent fed the LSDB capture and one fed the Service Layer capture of srv6-labs-22 hold the same graph, element for element, apart from fields only one source carries, which the note lists. DDTE contains no gNMI client code.
