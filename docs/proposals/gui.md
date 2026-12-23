# Proposal: GUI

Status: scope only. Roadmap sub-project 2; target release: Not scheduled. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

This is a platform sub-project. A web interface for operators: the topology by layer (IGP IPv4 and IPv6, composite), Flex-Algo topologies, link attributes with their provenance, live paths with their carriers and leases, and topology changes as they happen. Read-only in its first version.

## Depends on

WP3 snapshot and change stream. Development can start against the replay collector and the committed datasets.

## Acceptance criteria

Loads a snapshot and follows the change stream for srv6-labs-22 under replay; shows each layer and each Flex-Algo topology; shows a link flap from a replay scenario within one second of the change event; shows a path's nodes, links and SIDs for a TE scenario; never shows another tenant's paths. Built in its own repository under the same license and contribution rules.
