# WP3a handoff: GoBMP topology adapter

Branch `wp3a-normalizer`, first of three stacked WP3 changes (3a adapter, 3b store, 3c service). No proto changed and nothing here needs a database.

## What was built

- `internal/topology`: the source-neutral pieces.
  - `Adapter`, `Message` and `Change`. An adapter turns one source's raw messages into normalized changes. GoBMP is the first adapter. A gNMI adapter (WP3b) or an XR Service Layer feed would implement the same interface and produce the same elements with the same keys, so the store and the service never learn which source a change came from.
  - `keys.go`: the key formats (below), with a test that pins them.
- `internal/topology/gobmp`: the GoBMP adapter, applying `docs/notes/jalapeno-graph-mapping.md`.
  - One Node per router across IS-IS levels (fields merged, Level 2 wins a conflict and the conflict is logged; withdrawing one level removes the level, not the router).
  - uN SIDs on the Node, End.X/uA SIDs (with SID structure and the B flag) on the Link, ASLA entries on the Link including Flex-Algo affinity.
  - A link waits until both nodes exist and disappears with either one.
  - A missing delay, TE metric, bandwidth or affinity is unset, never zero. `max_link_bw_kbps` becomes bits per second.
  - Every IGP prefix kept and classified (loopback, SRv6 locator, point-to-point, other), one advertisement per node, level and prefix, re-advertised copies included.
  - BGP nodes from `peer` messages and EPE links, excluding any ASN that an IGP router owns; peering links merge the EPE link and the peer message when their addresses match; iBGP sessions make nothing.
  - Each message rebuilds only the elements it can have changed (a dependency index), and only elements whose content changed are reported. Order of arrival does not matter.

### Key formats

| Element | Key | Example |
| --- | --- | --- |
| Node | domain ID, IGP router ID | `0_0000.0000.0016` |
| Link | domain, MT, local node, local end, remote node, remote end (an end is `id<n>` or `ip<addr>`) | `0_mt2_0_0000.0000.0016_id8_0_0000.0000.0032_id5` |
| BGP node | ASN, BGP router ID | `100009_10.109.9.1` |
| Peering link | local node key, local IP, remote IP | `0_0000.0000.0016_10.1.1.1_10.1.1.2` |
| Prefix | CIDR (plus `_<RD>` for VPN) | `10.0.0.29/32` |
| Advertisement | prefix key, advertiser key, discriminator (IS-IS level here) | `10.0.0.29/32_0_0000.0000.0016_isis-l2` |

Layers: nodes and links are in the IGP and composite layer of each MT they carry (MT 0 is IPv4, MT 2 is IPv6); prefixes and advertisements are in the composite layer of their family; BGP nodes and peering links are in both composite layers.

## How this meets the WP3 acceptance criteria so far

The criteria that need a store (snapshots, change stream, restart) are 3b and 3c. What 3a proves:

| Criterion | Evidence |
| --- | --- |
| Graph matches the manifest | `TestMatchesManifest` on all three datasets: nodes, links per MT, links without delay, EPE links, BGP nodes, uN SIDs per algorithm |
| Replaying twice changes nothing | `TestReplayTwiceChangesNothing`: the second pass reports no changes and the state is identical |
| Arrival order does not matter | `TestArrivalOrderDoesNotMatter`: three seeded shuffles of every dataset give the same state |
| Agrees with Jalapeno where the rules agree | `TestAgainstJalapenoGraph`: same 17 nodes; every MT 2 link found in Jalapeno's IPv6 graph with the same number of uA SIDs |

Mutation checks I ran, each caught by a test: kbps not converted, absent delay turned into zero, a link emitted with one node missing, no IGP-ASN exclusion, Level 1 overriding Level 2, delay flag bits kept, node changes not propagating to links, locator class dropped. Two survived at first (the delay-mask one needed a flag-bit test value) and were closed.

## Findings from the dataset

- 108 links (54 per MT), 17 nodes, 7 BGP nodes, 117 advertisements, and prefixes classified as 53 locators, 34 loopbacks, 14 point-to-point and 2 other. All agree with the ingest note and the manifest.
- In srv6-labs-22 the four EPE links and four of the twelve eBGP sessions share addresses and merge; the other eight sessions are session-only (no peer SID).

## Decisions the brief did not specify

Recorded in `docs/open-questions.md` (rows dated 2026-12-14, WP3a). The ones to review:

1. **Unicast and VPN prefixes are not handled yet.** `unicast_prefix_v4/v6` and `l3vpn_v4/v6` messages are ignored without error. BGP advertisements need peer-to-node resolution and best-path handling that nothing in v0.1 needs yet. I propose a small 3a2 change after 3c.
2. **`PrefixAdvertisement.metric` is not optional in the API**, so an advertisement with no metric (locators and some point-to-point subnets) shows metric 0. That conflicts with "missing is absent, never zero". Proposal: make it `optional` in a small api PR.
3. **ASLA sub-TLV numbers** (1088 admin group, 1092 TE metric, 1096 SRLG, 1115 min/max delay, 1173 extended admin group) are the BGP-LS TLV numbers. The dataset only carries 1088, 1115 and 1173, so TE metric and SRLG are checked against synthetic bytes only.
4. Smaller: a link seen at both IS-IS levels is one Link (Level 2 wins); a delay value keeps only its 24 delay bits; GoBMP fields with no counterpart in the model (packet loss, residual bandwidth and so on) are not mapped; a peering link needs a node whose router ID matches the session's local BGP ID, otherwise it waits.

## CI results

All passed on PR #13: `lint, test, build` (includes the dataset tests), `e2e (preflight)` and `changes`. `api (buf, generated code)` was skipped by the path filter, since no proto changed.
