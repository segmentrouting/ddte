# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DDTE Authors
"""Compare a Service Layer capture with a GoBMP/Jalapeno ArangoDB export.

Both describe the same BGP-LS table. Elements are matched on their natural
identity (protocol, router IDs, addresses), not on DDTE keys, so this runs
without the SL-API adapter. A few values are compared for elements present in
both. Reads the first dump in the capture (Start to End).

    python3 lab/tools/slapicompare/compare.py CAPTURE.jsonl ARANGO_DIR
"""
import base64
import collections
import ipaddress
import json
import struct
import sys

PROTO = {"ISIS_L1": 1, "ISIS_L2": 2, "BGP": 7}


def sysid(b64):
    h = base64.b64decode(b64).hex()
    return f"{h[0:4]}.{h[4:8]}.{h[8:12]}"


def ip(b64):
    return str(ipaddress.ip_address(base64.b64decode(b64))) if b64 else ""


def be(b64):
    return int.from_bytes(base64.b64decode(b64), "big") if b64 else 0


def sl_entries(path):
    out, in_dump = [], False
    for line in open(path):
        r = json.loads(line)
        if r["kind"] == "start":
            in_dump = True
        elif r["kind"] == "end":
            break
        elif r["kind"] == "data" and in_dump:
            for e in r["message"]["Data"]["Entries"]:
                out.append(e)
    return out


def arango(dir_, name):
    return json.load(open(f"{dir_}/{name}.json"))


def node_id(d):
    n = d.get("IsisNodeId")
    return sysid(n["SystemId"]) if n else f"bgp:{d.get('Asn', 0)}"


def sl_nodes(es):
    out = {}
    for e in es:
        n = e["Data"].get("Node")
        if not n:
            continue
        p = PROTO[e["Data"]["Protocol"].replace("SL_BGPLS_TOPO_PROTOCOL_", "")]
        a = n.get("NodeAttr", {})
        out[(p, node_id(n["Node"]))] = {
            "name": a.get("NodeName", {}).get("Name", ""),
            "asn": n["Node"].get("Asn", 0),
        }
    return out


def gb_nodes(rows):
    return {(r["protocol_id"], r["igp_router_id"]): {"name": r.get("name", ""), "asn": r.get("asn", 0)} for r in rows}


def sl_links(es):
    out = {}
    for e in es:
        l = e["Data"].get("Link")
        if not l:
            continue
        p = PROTO[e["Data"]["Protocol"].replace("SL_BGPLS_TOPO_PROTOCOL_", "")]
        d, a = l["Link"], l.get("LinkAttr", {})
        ld = d.get("LinkDescr", {})
        lip = ip(ld.get("LocalIpv4") or ld.get("LocalIpv6"))
        rip = ip(ld.get("RemoteIpv4") or ld.get("RemoteIpv6"))
        key = (p, node_id(d["LocalNodeDescr"]) if p != 7 else "", node_id(d["RemoteNodeDescr"]) if p != 7 else "", lip, rip)
        bw = a.get("MaxBandwidth", {}).get("Bandwidth")
        out[key] = {
            "igp_metric": be(a.get("IgpMetric", {}).get("Metric")) if a.get("IgpMetric") else None,
            "delay_us": a.get("UniLinkDelay", {}).get("Delay"),
            "bandwidth_bps": round(struct.unpack(">f", base64.b64decode(bw))[0] * 8) if bw else None,
            "local_id": a.get("LinkLocRemId", {}).get("LocalId"),
            "remote_id": a.get("LinkLocRemId", {}).get("RemoteId"),
            "adj_sids": len(a.get("AdjSid", [])),
        }
    return out


def gb_links(rows):
    out = {}
    for r in rows:
        p = r["protocol_id"]
        key = (p, r["igp_router_id"] if p != 7 else "", r.get("remote_igp_router_id", "") if p != 7 else "",
               r.get("local_link_ip", ""), r.get("remote_link_ip", ""))
        out[key] = {
            "igp_metric": r.get("igp_metric"),
            "delay_us": r.get("unidir_link_delay"),
            "bandwidth_bps": r["max_link_bw_kbps"] * 1000 if r.get("max_link_bw_kbps") is not None else None,
            "local_id": r.get("local_link_id"),
            "remote_id": r.get("remote_link_id"),
            "adj_sids": len(r.get("ls_adjacency_sid", [])),
        }
    return out


def sl_prefixes(es):
    out = {}
    for e in es:
        x = e["Data"].get("Prefix")
        if not x:
            continue
        p = PROTO[e["Data"]["Protocol"].replace("SL_BGPLS_TOPO_PROTOCOL_", "")]
        d = x["Prefix"]
        pd = d["PrefixDescr"]
        mt = pd.get("MtId", {}).get("MtId", 0)
        out[(p, node_id(d["NodeDescr"]), ip(pd["Prefix"]), pd.get("PrefixLength", 0), mt)] = {
            "metric": x.get("PrefixAttr", {}).get("Metric", {}).get("Metric")}
    return out


def gb_prefixes(rows):
    out = {}
    for r in rows:
        mt = (r.get("mt_id_tlv") or {}).get("mt_id", 0)
        out[(r["protocol_id"], r["igp_router_id"], r["prefix"], r["prefix_len"], mt)] = {"metric": r.get("prefix_metric")}
    return out


def sl_sids(es):
    out = {}
    for e in es:
        x = e["Data"].get("Srv6Sid")
        if not x:
            continue
        p = PROTO[e["Data"]["Protocol"].replace("SL_BGPLS_TOPO_PROTOCOL_", "")]
        d, a = x["Srv6Sid"], x.get("Srv6SidAttr", {})
        s = d["Srv6SidDescr"]
        out[(p, node_id(d["NodeDescr"]), ip(s["Srv6Sid"]))] = {
            "mt": s.get("MtId", {}).get("MtId", 0),
            "behavior": a.get("EndPointBehavior", {}).get("EndPointBehavior"),
            "block_len": a.get("SidStruct", {}).get("LocatorBlockLen"),
        }
    return out


def gb_sids(rows):
    return {(r["protocol_id"], r["igp_router_id"], r["srv6_sid"]): {
        "mt": (r.get("mt_id_tlv") or {}).get("mt_id", 0),
        "behavior": (r.get("srv6_endpoint_behavior") or {}).get("endpoint_behavior"),
        "block_len": (r.get("srv6_sid_structure") or {}).get("locator_block_length"),
    } for r in rows}


def report(title, sl, gb, show=6):
    both = sorted(set(sl) & set(gb), key=str)
    only_sl = sorted(set(sl) - set(gb), key=str)
    only_gb = sorted(set(gb) - set(sl), key=str)
    diffs = collections.defaultdict(list)
    for k in both:
        for f in sl[k]:
            a, b = sl[k][f], gb[k].get(f)
            if a != b:
                diffs[f].append((k, a, b))
    print(f"## {title}\n")
    print(f"- Service Layer {len(sl)}, GoBMP {len(gb)}, in both {len(both)}, only Service Layer {len(only_sl)}, only GoBMP {len(only_gb)}")
    for f, v in sorted(diffs.items()):
        print(f"- `{f}` differs on {len(v)} of {len(both)} common elements, for example {v[0][0]}: Service Layer {v[0][1]!r}, GoBMP {v[0][2]!r}")
    if not diffs:
        print("- Compared values agree on every common element: " + ", ".join(sorted(next(iter(sl.values()), {}))))
    for label, ks in (("only in Service Layer", only_sl), ("only in GoBMP", only_gb)):
        for k in ks[:show]:
            print(f"  - {label}: {k}")
        if len(ks) > show:
            print(f"  - ... and {len(ks) - show} more {label}")
    print()


def main():
    cap, ad = sys.argv[1], sys.argv[2]
    es = sl_entries(cap)
    print(f"Service Layer dump: {len(es)} entries; all operations UPDATE: "
          f"{all(e['Operation'].endswith('UPDATE') for e in es)}\n")
    report("Nodes", sl_nodes(es), gb_nodes(arango(ad, "ls_node")))
    report("Links", sl_links(es), gb_links(arango(ad, "ls_link")))
    report("Prefixes", sl_prefixes(es), gb_prefixes(arango(ad, "ls_prefix")))
    report("SRv6 SIDs", sl_sids(es), gb_sids(arango(ad, "ls_srv6_sid")))


if __name__ == "__main__":
    main()
