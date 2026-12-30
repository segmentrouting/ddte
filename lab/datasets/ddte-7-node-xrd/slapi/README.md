# ddte-7-node-xrd: Service Layer capture

One capture of the IOS XR Service Layer BGP-LS stream (`SLBgplsTopoNotifStream`) from the two route reflectors of the srv6-labs DDTE 7-node lab, `r05` and `r06`, taken on 2026-12-30 with `ddte-collector-slapi -capture` against both at once. `capture.jsonl` has one JSON Lines record per event, in the format of `internal/slapi` (`connect`, `start`, `data`, `end`, `disconnect`; messages as protobuf JSON, bytes in base64). Router names are the lab's. It holds no credentials.

The lab is IOS XR 25.4.1 XRd with IS-IS Level 2 only, MT 0 and MT 2, Flex-Algo 128 and 129. There is no Level 1. This is not the `ddte-7-node` dataset: that one is generated, and its interface IDs and point-to-point addresses differ from the real lab's (none of the 40 link keys are the same), so this capture has no GoBMP recording to compare with yet. The live check in the item 1a proposal takes that recording from the same lab.

## Timeline (UTC, 2026-12-30)

Times are when the first message of each event reached the collector. `r05` and `r06` report every event within about 5 ms of each other. Each event below was caused on the lab's routers by the maintainer; the maintainer's estimate of how fast the API answered is in the last column. The maintainer did not record the times of the steps on the routers, so these are estimates, not measurements.

| Time | What the stream carried | Answer |
| --- | --- | --- |
| 04:12:50 to 04:12:57 | Four subscription attempts to each router, each refused with `Unauthenticated` (a wrong router login). A new collector run followed. | |
| 04:14:20.55 | The collector connected to both routers. `Start` at .576, then 147 `data` messages per router (7 nodes, 40 links, 79 prefixes, 21 SRv6 SIDs, one entry per message), then `End` at .586 (`r06`) and .591 (`r05`). | |
| 04:15:41.200 | Link `r03` to `r04` down, the `r03` side: `DELETE` of its IPv4 (MT 0) and IPv6 (MT 2) link entries and the two point-to-point prefixes. At .203 the same four entries came back as `UPDATE`, and at .241 they were deleted again. | Within 1 to 2 seconds |
| 04:16:06.896 | The other side of the same link, `r04` to `r03`: `DELETE` of both link entries, `UPDATE` at .897, `DELETE` again at .932. This is 25.7 seconds after the first side. | Within 1 to 2 seconds |
| 04:16:23.300 | The link back up: `UPDATE` of the prefixes, then of `r04` to `r03` at 24.199 and `r03` to `r04` at 24.502. | Within 1 to 2 seconds |
| 04:16:53.206 | Prefix down: `DELETE` of `r07`'s two host prefixes (`10.107.1.0/24`, `fc00:0:107:1::/64`), `UPDATE` at .208, `DELETE` at .239. | Within 1 to 2 seconds |
| 04:17:15.970 | Prefix up: `UPDATE` of both. | Within 1 to 2 seconds |
| 04:17:55.043 | SID removal: `UPDATE` of `r03`'s links to `r02` and `r04` (MT 2, their End.X SIDs changed), `DELETE` of the SRv6 SID `fc00:2:3::` and its prefix `fc00:2:3::/48`, `UPDATE` of both at .048, `DELETE` again at .076. | Within 1 to 2 seconds |
| 04:18:09.575 | SID re-added: `UPDATE` of the links, the SID and the prefix. | Within 1 to 2 seconds |
| 04:19:42.266 | Link `r02` to `r03` down, the `r02` side: `DELETE` of both link entries, `UPDATE` at .268, `DELETE` at .303. | |
| 04:19:45.694 | Node `r03` removed: `DELETE` of its three SIDs, its 9 prefixes, its links in both directions and the node entry (19 entries); the same 19 as `UPDATE` at .696; then `DELETE` again at .729 to .767. Some link deletes arrive after the node's own delete. | More than 30 seconds (an estimate) |
| 04:20:55.292 | Node `r03` back: `UPDATE` of its prefixes, SIDs, node entry and links, the last records in the capture. | |

BGP restart: the maintainer restarted the BGP process on one route reflector during the capture. It produced no message: no `Start`, `End`, error or disconnect on either stream between 04:14:20 and the last record at 04:20:55, and the streams went on carrying the events above. The time of the restart was not recorded with the capture.

## What the capture shows

- The entries are all `ISIS_L2`. `InstanceId` is empty in all 550 entries, so the BGP-LS identifier is 0.
- A router-side change is often reported as `DELETE`, `UPDATE`, `DELETE` of the same entries within 40 ms. The last message of each run says what the topology is.
- A link is two directed entries, reported by their own routers, so a link going down shows twice, 25.7 seconds apart here (12 seconds apart in the 22-node capture).
- A `DELETE` carries only the descriptors: node IDs, interface addresses and, for IPv6, `MtId`. The interface IDs (`LinkLocRemId`) are in the attributes of the `UPDATE`, so a link delete names a link by addresses.
- Node `MtId` is `[{}, {MtId: 2}]` in all 18 node entries here; the 22-node capture has `16386` (MT 2 with the A flag) on two Level 1 nodes.
- Level 1 deletes are not covered: this lab has no Level 1.
