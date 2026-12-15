# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DSDN Authors
"""Independent oracle for the golden path requests.

Reads the raw ArangoDB export of srv6-labs-22 and requests.json, and writes
expected_paths.json: for each request, every optimal path and the one the
encoding rules choose. It shares no code with DSDN and runs none of it.

It applies the ingest rules of docs/notes/jalapeno-graph-mapping.md by
itself:
  * IS-IS Level 1 and Level 2 records of a router are one node.
  * The IPv6 topology (MT 2) is used, because the paths are SRv6 paths.
  * Affinity comes from the application-specific link attributes (ASLA) that
    carry the Flex-Algo application bit, not from the legacy admin group.
  * A missing delay is absent, never zero. A link without a delay cannot be
    used by a computation that minimises delay.
  * Delays stay in microseconds.

The oracle never writes carriers. expected_carriers.json is derived by hand
and approved by the maintainer.

Usage: python -I oracle.py --export <arango dir> --requests requests.json \
           --attributes operator_attributes.json --out expected_paths.json
"""

import argparse
import base64
import json
import struct
import sys

import networkx as nx

FLEX_ALGO_APP_BIT = 0x10  # first byte of the standard application bit mask
SUBTLV_ADMIN_GROUP = 1088
SUBTLV_EXT_ADMIN_GROUP = 1173
ISIS_PROTOCOLS = (1, 2)
IPV6_MT = 2
METRIC_IGP, METRIC_DELAY = 0, 1  # Flex-Algo metric types


def load(export, name):
    with open(f"{export}/{name}.json", encoding="utf-8") as f:
        return json.load(f)


def affinity(link):
    """The link's affinity mask from the ASLA with the Flex-Algo bit, or None."""
    for asla in link.get("app_spec_link_attr") or []:
        if base64.b64decode(asla["std_app_id_bit_mask"])[0] & FLEX_ALGO_APP_BIT == 0:
            continue
        found = {}
        for sub in asla["sub_tlvs"]:
            raw = base64.b64decode(sub["sub_tlv_value"])
            found[sub["sub_tlv_type"]] = struct.unpack(">I", raw[:4])[0]
        # The extended admin group wins; the legacy one is the fallback.
        return found.get(SUBTLV_EXT_ADMIN_GROUP, found.get(SUBTLV_ADMIN_GROUP))
    return None


class Network:
    """The merged IGP model the requests are computed against."""

    def __init__(self, export):
        self.nodes = {}  # name -> {"key": (domain, igp id), "algorithms": set}
        flex = {}
        for n in load(export, "ls_node"):
            if n["protocol_id"] not in ISIS_PROTOCOLS:
                continue
            node = self.nodes.setdefault(
                n["name"], {"key": (n["domain_id"], n["igp_router_id"]), "algorithms": set()}
            )
            assert node["key"] == (n["domain_id"], n["igp_router_id"]), n["name"]
            node["algorithms"] |= set(n.get("sr_algorithm", []))
            for d in n.get("flex_algo_definition", []):
                spec = (d["metric_type"], tuple(d["sub_tlv"].get("include_any", [])))
                assert flex.setdefault(d["flex_algo"], spec) == spec, "conflicting definitions"
        self.flex = flex
        by_id = {v["key"]: k for k, v in self.nodes.items()}

        self.links = {}  # (from, lid, to, rid) -> attributes
        for lk in load(export, "ls_link"):
            if lk["protocol_id"] not in ISIS_PROTOCOLS:
                continue
            if lk.get("mt_id_tlv", {}).get("mt_id", 0) != IPV6_MT:
                continue
            src = by_id[(lk["domain_id"], lk["igp_router_id"])]
            dst = by_id[(lk["domain_id"], lk["remote_igp_router_id"])]
            key = (src, lk["local_link_id"], dst, lk["remote_link_id"])
            assert key not in self.links, f"duplicate link {key}"
            self.links[key] = {
                "igp": lk["igp_metric"],
                "delay": lk.get("unidir_link_delay"),  # None means absent
                "affinity": affinity(lk),
            }
        pairs = {(k[0], k[2]) for k in self.links}
        assert len(pairs) == len(self.links), "parallel links are not supported by this oracle"


def algorithm_graph(net, algo, metric):
    """The topology a router computes for an algorithm, as a networkx graph.
    metric is "igp" or "delay"; edge weight w is in that metric."""
    g = nx.DiGraph()
    if algo == 0:
        members = set(net.nodes)
        masks = None
    else:
        _, include_any = net.flex[algo]
        members = {n for n, v in net.nodes.items() if algo in v["algorithms"]}
        masks = include_any
    g.add_nodes_from(members)
    for (src, lid, dst, rid), a in net.links.items():
        if src not in members or dst not in members:
            continue
        if masks is not None and not any((a["affinity"] or 0) & m for m in masks):
            continue
        if metric == "delay":
            if a["delay"] is None:
                continue  # absent, not zero
            w = a["delay"]
        else:
            w = a["igp"]
        g.add_edge(src, dst, w=w, lid=lid, rid=rid)
    return g


def native_metric(net, algo):
    """The metric routers forward by in an algorithm: IGP metric for algorithm
    0, the Flex-Algo definition's metric type otherwise."""
    if algo == 0:
        return "igp"
    return {METRIC_IGP: "igp", METRIC_DELAY: "delay"}[net.flex[algo][0]]


def resolve_metric(net, profile):
    """The metric a request optimises. Only algorithm 0 may optimise a metric
    other than its own, because a Flex-Algo's topology is fixed by its
    definition: a path may only use links the algorithm's routers can use."""
    algo = profile["algorithm"]
    want = profile.get("metric", "algorithm-default")
    if want == "algorithm-default":
        return native_metric(net, algo)
    assert algo == 0 or want == native_metric(net, algo), "a Flex-Algo request cannot change the metric"
    return want


def passes(attrs, name, scope, flt):
    """Fail closed: an element without the attribute does not pass."""
    v = attrs.get(scope, {}).get(name, {}).get(flt["attribute"])
    if v is None:
        return False
    ops = {
        "eq": lambda a, b: a == b, "ne": lambda a, b: a != b,
        "lt": lambda a, b: a < b, "le": lambda a, b: a <= b,
        "gt": lambda a, b: a > b, "ge": lambda a, b: a >= b,
    }
    return ops[flt["op"]](v, flt["value"])


def constrain(g, req, attrs):
    """Apply the request's constraints to a copy of the algorithm graph."""
    prof = req["profile"]
    c = g.copy()
    drop = set(prof.get("avoid", []))
    for flt in prof.get("where", []):
        if flt["scope"] == "node":
            drop |= {n for n in c if not passes(attrs, n, "node", flt)}
    drop -= {req["source"], req["destination"]}
    c.remove_nodes_from(drop)
    for flt in prof.get("where", []):
        if flt["scope"] == "link":
            for u, v, d in list(c.edges(data=True)):
                if not passes(attrs, f"{u}:{d['lid']}", "link", flt):
                    c.remove_edge(u, v)
    return c


def sort_key(net, g, path):
    """Rule 10: lower node keys first, then lower link keys. Link keys compare
    by their numeric link IDs, so 9 sorts before 10."""
    nodes = [net.nodes[n]["key"] for n in path]
    links = [(g[a][b]["lid"], g[a][b]["rid"]) for a, b in zip(path, path[1:])]
    return (nodes, links)


def optimal_paths(g, src, dst):
    try:
        return [p for p in nx.all_shortest_paths(g, src, dst, weight="w")]
    except (nx.NetworkXNoPath, nx.NodeNotFound):
        return []


def request_paths(net, g, req):
    """All optimal simple paths for a request, including any required node."""
    src, dst = req["source"], req["destination"]
    must = req["profile"].get("include", [])
    if not must:
        return optimal_paths(g, src, dst)
    assert len(must) == 1, "the oracle supports one required node per request"
    out, best = [], None
    for a in optimal_paths(g, src, must[0]):
        for b in optimal_paths(g, must[0], dst):
            p = a + b[1:]
            if len(set(p)) != len(p):
                continue  # not a simple path
            cost = sum(g[x][y]["w"] for x, y in zip(p, p[1:]))
            if best is None or cost < best:
                best, out = cost, []
            if cost == best:
                out.append(p)
    return out


def describe(g, path):
    hops = []
    for a, b in zip(path, path[1:]):
        e = g[a][b]
        hops.append({"from": a, "to": b, "local_link_id": e["lid"],
                     "remote_link_id": e["rid"], "cost": e["w"]})
    return {"nodes": path, "hops": hops, "cost": sum(h["cost"] for h in hops)}


def segment_table(native, path):
    """For every pair of positions i < j on the chosen path, in the algorithm's
    own topology and metric (what the routers forward by): the cost of the
    path between the two positions, the shortest cost between the two nodes,
    and how many paths share that shortest cost. A uN for position j, used at
    position i, reproduces the path only if the two costs are equal; it is the
    only route only if the count is 1."""
    out = []
    for i in range(len(path)):
        for j in range(i + 1, len(path)):
            own = sum(native[x][y]["w"] for x, y in zip(path[i:j], path[i + 1:j + 1]))
            shortest = optimal_paths(native, path[i], path[j])
            best = sum(native[x][y]["w"] for x, y in zip(shortest[0], shortest[0][1:]))
            out.append({"from_index": i, "to_index": j, "path_cost": own,
                        "shortest_cost": best, "shortest_path_count": len(shortest)})
    return out


def solve(net, req, attrs):
    prof = req["profile"]
    metric = resolve_metric(net, prof)
    native = algorithm_graph(net, prof["algorithm"], native_metric(net, prof["algorithm"]))
    g = constrain(algorithm_graph(net, prof["algorithm"], metric), req, attrs)
    paths = request_paths(net, g, req)
    paths.sort(key=lambda p: sort_key(net, g, p))
    res = {"id": req["id"], "algorithm": prof["algorithm"], "metric": metric}
    if not paths:
        res["no_path"] = True
        return res
    res["paths"] = [describe(g, p) for p in paths]
    res["chosen"] = res["paths"][0]  # the first, by rule 10
    res["segment_costs"] = segment_table(native, paths[0])
    return res


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--export", required=True)
    ap.add_argument("--requests", required=True)
    ap.add_argument("--attributes", required=True)
    ap.add_argument("--out", required=True)
    a = ap.parse_args()
    net = Network(a.export)
    with open(a.requests, encoding="utf-8") as f:
        reqs = json.load(f)["requests"]
    with open(a.attributes, encoding="utf-8") as f:
        attrs = json.load(f)["values"]
    out = {"requests": [solve(net, r, attrs) for r in reqs]}
    with open(a.out, "w", encoding="utf-8") as f:
        json.dump(out, f, indent=2, sort_keys=True)
        f.write("\n")


if __name__ == "__main__":
    sys.exit(main())
