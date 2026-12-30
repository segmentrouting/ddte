# Live GoBMP withdrawal

Two messages captured from live GoBMP in the srv6-labs DDTE 7-node lab (router
and peer identifiers are lab values):

- `add_r04_r03_mt2.json`: the add of the link from 0000.0000.0004 to
  0000.0000.0003, MT 2. It carries `local_link_id` and `remote_link_id`.
- `del_r03_r04_mt2.json`: the del of the link from 0000.0000.0003 to
  0000.0000.0004, MT 2. It carries only the interface addresses, no link IDs.

The two are the opposite ends of one adjacency, so the pair is the evidence
for the bug, not a matching add and del. The tests derive the add that
matches the del (the same message from the other end: nodes, link IDs and
addresses swapped) in code, so these files are exactly as captured.
