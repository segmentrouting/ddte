# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DDTE Authors
"""Independent oracle for the TE scenarios.

Reads the raw ArangoDB export of srv6-labs-22 and requests.json, and writes
expected_paths.json: for each request, every optimal path and the one the
encoding rules choose. It shares no code with DDTE and runs none of it.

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

Two-way check: a directed link is used only when its reverse (the same
interfaces, seen from the other router) is also in the data, as IS-IS does.

Parallel links are supported: a hop is a (from, to, link) triple, and equal-cost
parallel links are equal-cost paths.

Usage: python -I oracle.py --format arango|gobmp --export <dir> \
           --requests requests.json --attributes operator_attributes.json \
           --out expected_paths.json
  --format arango  the raw ArangoDB export (one JSON array per collection)
  --format gobmp   the GoBMP JSON Lines files of a generated dataset
"""

import argparse
import base64
import itertools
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


def load(export, fmt, name):
    if fmt == "arango":
        with open(f"{export}/{name}.json", encoding="utf-8") as f:
            return json.load(f)
    with open(f"{export}/gobmp.parsed.{name}.jsonl", encoding="utf-8") as f:
        return [json.loads(line) for line in f if line.strip()]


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

    def __init__(self, export, fmt):
        self.nodes = {}  # name -> {"key": (domain, igp id), "algorithms": set}
        flex = {}
        for n in load(export, fmt, "ls_node"):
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
        for lk in load(export, fmt, "ls_link"):
            if lk["protocol_id"] not in ISIS_PROTOCOLS:
                continue
            if (lk.get("mt_id_tlv") or {}).get("mt_id", 0) != IPV6_MT:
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


def algorithm_graph(net, algo, metric):
    """The topology a router computes for an algorithm, as a networkx DiGraph.
    An edge joins two routers and holds every usable link between them in
    "links" (each with its weight w in the given metric); the edge's own
    weight w is the cheapest of them."""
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
        if (dst, rid, src, lid) not in net.links:
            continue  # IS-IS uses a link only when both ends report it
        if masks is not None and not any((a["affinity"] or 0) & m for m in masks):
            continue
        if metric == "delay":
            if a["delay"] is None:
                continue  # absent, not zero
            w = a["delay"]
        else:
            w = a["igp"]
        if not g.has_edge(src, dst):
            g.add_edge(src, dst, links=[])
        g[src][dst]["links"].append({"w": w, "lid": lid, "rid": rid})
    for _, _, d in g.edges(data=True):
        d["w"] = min(link["w"] for link in d["links"])
    return g


def native_metric(net, algo):
    """The metric routers forward by in an algorithm: IGP metric for algorithm
    0, the Flex-Algo definition's metric type otherwise."""
    if algo == 0:
        return "igp"
    return {METRIC_IGP: "igp", METRIC_DELAY: "delay"}[net.flex[algo][0]]


def resolve_metric(net, intent_template):
    """The metric a request optimises. Only algorithm 0 may optimise a metric
    other than its own, because a Flex-Algo's topology is fixed by its
    definition: a path may only use links the algorithm's routers can use."""
    algo = intent_template["algorithm"]
    want = intent_template.get("metric", "algorithm-default")
    if want == "algorithm-default":
        return native_metric(net, algo)
    assert algo == 0 or want == native_metric(net, algo), "a Flex-Algo request cannot change the metric"
    return want


def passes(attrs, name, scope, flt):
    """Fail closed: an element without the attribute does not pass."""
    v = attrs.get(scope, {}).get(name, {}).get(flt["attribute"])
    if v is None:
        return False
    want = flt["value"]
    ops = {
        "eq": lambda a, b: a == b, "ne": lambda a, b: a != b,
        "lt": lambda a, b: a < b, "le": lambda a, b: a <= b,
        "gt": lambda a, b: a > b, "ge": lambda a, b: a >= b,
        # For list attributes such as a link's country codes:
        "within": lambda a, b: all(x in b for x in a),   # every element is allowed
        "excludes": lambda a, b: not any(x in b for x in a),  # no element is forbidden
    }
    return ops[flt["op"]](v, want)


def constrain(g, req, attrs):
    """Apply the request's constraints to a copy of the algorithm graph."""
    prof = req["intent_template"]
    c = nx.DiGraph()
    c.add_nodes_from(g.nodes)
    for u, v, d in g.edges(data=True):
        c.add_edge(u, v, links=[dict(x) for x in d["links"]])
    drop = set(prof.get("avoid", []))
    for flt in prof.get("where", []):
        if flt["scope"] == "node":
            drop |= {n for n in c if not passes(attrs, n, "node", flt)}
    drop -= {req["source"], req["destination"]}
    c.remove_nodes_from(drop)
    for flt in prof.get("where", []):
        if flt["scope"] != "link":
            continue
        for u, v, d in list(c.edges(data=True)):
            d["links"] = [x for x in d["links"] if passes(attrs, f"{u}:{x['lid']}", "link", flt)]
            if not d["links"]:
                c.remove_edge(u, v)
    for _, _, d in c.edges(data=True):
        d["w"] = min(link["w"] for link in d["links"])
    return c


# A path is (nodes, links): the router names and, per hop, the link used.

def expand(g, nodes):
    """Every link-level path for a node path: equal-cost parallel links are
    equal-cost paths."""
    hops = []
    for a, b in zip(nodes, nodes[1:]):
        e = g[a][b]
        hops.append([x for x in e["links"] if x["w"] == e["w"]])
    return [(nodes, list(combo)) for combo in itertools.product(*hops)]


def optimal_paths(g, src, dst):
    try:
        node_paths = list(nx.all_shortest_paths(g, src, dst, weight="w"))
    except (nx.NetworkXNoPath, nx.NodeNotFound):
        return []
    return [p for nodes in node_paths for p in expand(g, nodes)]


def path_cost(path):
    return sum(x["w"] for x in path[1])


def sort_key(net, path):
    """Rule 10: lower node keys first, then lower link keys. Link keys compare
    by their numeric link IDs, so 9 sorts before 10."""
    nodes, links = path
    return ([net.nodes[n]["key"] for n in nodes], [(x["lid"], x["rid"]) for x in links])


def request_paths(g, req):
    """All optimal simple paths for a request, including any required node."""
    src, dst = req["source"], req["destination"]
    must = req["intent_template"].get("include", [])
    if not must:
        return optimal_paths(g, src, dst)
    assert len(must) == 1, "the oracle supports one required node per request"
    out, best = [], None
    for a in optimal_paths(g, src, must[0]):
        for b in optimal_paths(g, must[0], dst):
            nodes = a[0] + b[0][1:]
            if len(set(nodes)) != len(nodes):
                continue  # not a simple path
            p = (nodes, a[1] + b[1])
            cost = path_cost(p)
            if best is None or cost < best:
                best, out = cost, []
            if cost == best:
                out.append(p)
    return out


def describe(path):
    nodes, links = path
    hops = [{"from": a, "to": b, "local_link_id": x["lid"], "remote_link_id": x["rid"], "cost": x["w"]}
            for (a, b), x in zip(zip(nodes, nodes[1:]), links)]
    return {"nodes": nodes, "hops": hops, "cost": path_cost(path)}


def link_weight(g, a, b, lid, rid):
    for x in g[a][b]["links"]:
        if (x["lid"], x["rid"]) == (lid, rid):
            return x["w"]
    return None


def usable(g, path):
    """Whether the request's constraints leave every hop of a native path usable."""
    nodes, links = path
    return all(g.has_edge(a, b) and link_weight(g, a, b, x["lid"], x["rid"]) is not None
               for (a, b), x in zip(zip(nodes, nodes[1:]), links))


def segment_table(native, constrained, path):
    """For every pair of positions i < j on the chosen path, in the algorithm's
    own topology and metric (what the routers forward by):
      path_cost            the cost of the path between the two positions
      shortest_cost        the shortest cost between the two routers
      shortest_path_count  how many link-level paths share that cost
      all_shortest_valid   whether every one of them satisfies the request's
                           constraints
      crosses_parallel_links  whether any hop of the path between the two
                           positions is over a pair of routers that have more
                           than one link: a reservation sits on one link
    A uN for position j, used at position i, reproduces the path only if the
    two costs are equal and all_shortest_valid holds. It is also the only route
    if the count is 1, which a path that must be exact requires."""
    nodes, links = path
    out = []
    for i in range(len(nodes)):
        for j in range(i + 1, len(nodes)):
            own = sum(link_weight(native, a, b, x["lid"], x["rid"])
                      for (a, b), x in zip(zip(nodes[i:j], nodes[i + 1:j + 1]), links[i:j]))
            shortest = optimal_paths(native, nodes[i], nodes[j])
            out.append({"from_index": i, "to_index": j, "path_cost": own,
                        "shortest_cost": path_cost(shortest[0]),
                        "shortest_path_count": len(shortest),
                        "all_shortest_valid": all(usable(constrained, p) for p in shortest),
                        "crosses_parallel_links": any(len(native[a][b]["links"]) > 1
                                                      for a, b in zip(nodes[i:j], nodes[i + 1:j + 1]))})
    return out


def solve(net, req, attrs):
    prof = req["intent_template"]
    metric = resolve_metric(net, prof)
    native = algorithm_graph(net, prof["algorithm"], native_metric(net, prof["algorithm"]))
    g = constrain(algorithm_graph(net, prof["algorithm"], metric), req, attrs)
    # Whether a native link survives the constraints is judged on the
    # constrained graph, whose weights may be in another metric.
    paths = request_paths(g, req)
    paths.sort(key=lambda p: sort_key(net, p))
    res = {"id": req["id"], "algorithm": prof["algorithm"], "metric": metric}
    if not paths:
        res["no_path"] = True
        return res
    res["paths"] = [describe(p) for p in paths]
    res["chosen"] = res["paths"][0]  # the first, by rule 10
    res["segment_costs"] = segment_table(native, g, paths[0])
    return res


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--format", required=True, choices=["arango", "gobmp"])
    ap.add_argument("--export", required=True)
    ap.add_argument("--requests", required=True)
    ap.add_argument("--attributes", required=True)
    ap.add_argument("--out", required=True)
    a = ap.parse_args()
    net = Network(a.export, a.format)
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
