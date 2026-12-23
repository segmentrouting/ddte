# Proposal: IS-IS LSDB over gNMI (networks without BGP-LS)

Status: not started. Roadmap sub-project 1b; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

A second, independent topology source: the routers' own IS-IS link-state database, streamed with gnmic to NATS JetStream and normalized by a new adapter in the topology service, beside the GoBMP adapter. It works where BGP-LS is not deployed, including FRR/Linux labs. Subscriptions go to one or two Level 1-2 routers per Level 1 area, which together hold every level's database; in srv6-labs-22 that is xrd15 and xrd16. The YANG model is OpenConfig where it covers SRv6 locators and uN SIDs, End.X sub-TLVs with the B flag, Flex-Algo definitions, application-specific link attributes and node MSD; otherwise the IOS XR native IS-IS operational model.

## Depends on

WP3 (topology model and store). The capture and the mapping note can be done first.

## Acceptance criteria

A gnmic capture with one link flap is committed under `lab/datasets/srv6-labs-22/gnmi/`. `docs/notes/isis-lsdb-mapping.md` sets out the mapping in the style of the Jalapeno note, including which gnmic output format carries deletes. The adapter builds links only from IS neighbor entries both ends report, handles LAN pseudonodes, merges the same LSP from several subscriptions by sequence number, and treats purges and expiry as deletes. A configured domain ID per IS-IS instance gives Node keys identical to the BGP-LS feed. Replaying the LSDB capture and the GoBMP dataset of srv6-labs-22 produces the same graph, element for element, apart from fields only one source carries, which the note lists. DDTE contains no gNMI client code.
