// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package ctl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

var layers = map[string]topologypb.Layer{
	"igp-v4":       topologypb.Layer_LAYER_IGP_V4,
	"igp-v6":       topologypb.Layer_LAYER_IGP_V6,
	"composite-v4": topologypb.Layer_LAYER_COMPOSITE_V4,
	"composite-v6": topologypb.Layer_LAYER_COMPOSITE_V6,
}

func runTopology(ctx context.Context, args []string, o Options) error {
	if len(args) == 0 || args[0] != "show" {
		return fmt.Errorf("%w: topology takes the verb show", errUsage)
	}
	var c common
	var layer string
	fs := newFlags("topology show", o, &c)
	fs.StringVar(&layer, "layer", "", "limit to one layer: igp-v4, igp-v6, composite-v4 or composite-v6 (default: all)")
	pos, err := parse(fs, args[1:])
	if err != nil {
		return err
	}
	what := "summary"
	if len(pos) > 1 {
		return fmt.Errorf("%w: topology show takes at most one of nodes, links, prefixes", errUsage)
	}
	if len(pos) == 1 {
		what = pos[0]
		if what != "nodes" && what != "links" && what != "prefixes" {
			return fmt.Errorf("%w: cannot show %q; use nodes, links or prefixes", errUsage, what)
		}
	}
	req := &topologypb.GetSnapshotRequest{}
	if layer != "" {
		l, ok := layers[layer]
		if !ok {
			return fmt.Errorf("%w: unknown layer %q", errUsage, layer)
		}
		req.Layers = []topologypb.Layer{l}
	}
	conn, closeConn, err := connect(o, c, c.platform, false)
	if err != nil {
		return err
	}
	defer closeConn()

	seq, els, err := snapshot(ctx, topologypb.NewTopologyServiceClient(conn), req)
	if err != nil {
		return err
	}
	return showTopology(o.Out, c.output, what, seq, els)
}

// snapshot reads every chunk of a snapshot. An element in several layers
// arrives once per layer, so it is kept once, by its key.
func snapshot(ctx context.Context, cl topologypb.TopologyServiceClient, req *topologypb.GetSnapshotRequest) (uint64, []*topologypb.Element, error) {
	stream, err := cl.GetSnapshot(ctx, req)
	if err != nil {
		return 0, nil, fmt.Errorf("read the topology: %w", err)
	}
	var (
		seq  uint64
		out  []*topologypb.Element
		seen = map[string]bool{}
	)
	for {
		r, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return seq, out, nil
		}
		if err != nil {
			return 0, nil, fmt.Errorf("read the topology: %w", err)
		}
		seq = r.GetSequence()
		for _, el := range r.GetElements() {
			k := fmt.Sprintf("%T/%s", el.GetKind(), elementKey(el))
			if !seen[k] {
				seen[k] = true
				out = append(out, el)
			}
		}
	}
}

func elementKey(el *topologypb.Element) string {
	switch {
	case el.GetNode() != nil:
		return el.GetNode().GetKey()
	case el.GetBgpNode() != nil:
		return el.GetBgpNode().GetKey()
	case el.GetPrefix() != nil:
		return el.GetPrefix().GetKey()
	case el.GetLink() != nil:
		return el.GetLink().GetKey()
	case el.GetBgpPeeringLink() != nil:
		return el.GetBgpPeeringLink().GetKey()
	case el.GetPrefixAdvertisement() != nil:
		return el.GetPrefixAdvertisement().GetKey()
	}
	return ""
}

func showTopology(w io.Writer, format, what string, seq uint64, els []*topologypb.Element) error {
	var nodes []*topologypb.Node
	var links []*topologypb.Link
	var prefixes []*topologypb.Prefix
	counts := map[string]int{}
	for _, el := range els {
		switch {
		case el.GetNode() != nil:
			nodes = append(nodes, el.GetNode())
			counts["nodes"]++
		case el.GetLink() != nil:
			links = append(links, el.GetLink())
			counts["links"]++
		case el.GetPrefix() != nil:
			prefixes = append(prefixes, el.GetPrefix())
			counts["prefixes"]++
		case el.GetBgpNode() != nil:
			counts["bgp nodes"]++
		case el.GetBgpPeeringLink() != nil:
			counts["bgp peering links"]++
		case el.GetPrefixAdvertisement() != nil:
			counts["prefix advertisements"]++
		}
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].GetName() < nodes[j].GetName() })
	names := map[string]string{}
	for _, n := range nodes {
		names[n.GetKey()] = n.GetName()
	}
	sort.Slice(links, func(i, j int) bool {
		a, b := links[i], links[j]
		return names[a.GetLocalNodeKey()]+names[a.GetRemoteNodeKey()]+a.GetKey() < names[b.GetLocalNodeKey()]+names[b.GetRemoteNodeKey()]+b.GetKey()
	})
	sort.Slice(prefixes, func(i, j int) bool { return prefixes[i].GetPrefix() < prefixes[j].GetPrefix() })

	if format == "json" {
		sel := els
		switch what {
		case "nodes":
			sel = filter(els, func(e *topologypb.Element) bool { return e.GetNode() != nil })
		case "links":
			sel = filter(els, func(e *topologypb.Element) bool { return e.GetLink() != nil })
		case "prefixes":
			sel = filter(els, func(e *topologypb.Element) bool { return e.GetPrefix() != nil })
		}
		return printList(w, sel)
	}

	switch what {
	case "nodes":
		rows := make([][]string, 0, len(nodes))
		for _, n := range nodes {
			rows = append(rows, []string{n.GetName(), strings.Join(n.GetRouterIds(), ","), uints(n.GetSrAlgorithms()), sidsOf(n), n.GetKey()})
		}
		table(w, []string{"NAME", "ROUTER-IDS", "ALGORITHMS", "uN SIDS", "KEY"}, rows)
	case "links":
		rows := make([][]string, 0, len(links))
		for _, l := range links {
			rows = append(rows, []string{
				dash(names[l.GetLocalNodeKey()]), dash(names[l.GetRemoteNodeKey()]), afOf(l.GetMtId()),
				strconv.Itoa(int(l.GetIgpMetric())), optUs(l.DelayUs), l.GetKey(),
			})
		}
		table(w, []string{"FROM", "TO", "AF", "IGP-METRIC", "DELAY", "KEY"}, rows)
	case "prefixes":
		rows := make([][]string, 0, len(prefixes))
		for _, p := range prefixes {
			rows = append(rows, []string{p.GetPrefix() + "/" + strconv.Itoa(int(p.GetLength())), strings.TrimPrefix(p.GetPrefixClass().String(), "PREFIX_CLASS_"), p.GetKey()})
		}
		table(w, []string{"PREFIX", "CLASS", "KEY"}, rows)
	default:
		_, _ = fmt.Fprintf(w, "Topology sequence %d\n\n", seq)
		keys := make([]string, 0, len(counts))
		for k := range counts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		rows := make([][]string, 0, len(keys))
		for _, k := range keys {
			rows = append(rows, []string{k, strconv.Itoa(counts[k])})
		}
		table(w, []string{"ELEMENT", "COUNT"}, rows)
	}
	return nil
}

func filter(els []*topologypb.Element, keep func(*topologypb.Element) bool) []*topologypb.Element {
	var out []*topologypb.Element
	for _, e := range els {
		if keep(e) {
			out = append(out, e)
		}
	}
	return out
}

func uints(v []uint32) string {
	s := make([]string, len(v))
	for i, x := range v {
		s[i] = strconv.Itoa(int(x))
	}
	return strings.Join(s, ",")
}

// sidsOf lists a node's uN SIDs, one per algorithm.
func sidsOf(n *topologypb.Node) string {
	var s []string
	for _, sid := range n.GetNodeSids() {
		s = append(s, sid.GetSid())
	}
	return strings.Join(s, ",")
}

// optUs prints a measured delay, or a dash when the link has none: an absent
// value is not zero.
func optUs(v *uint32) string {
	if v == nil {
		return "-"
	}
	return strconv.Itoa(int(*v)) + "us"
}

// afOf names a link's IS-IS topology by its address family: topology 0 is the
// standard topology, which carries IPv4, and topology 2 is IPv6 unicast
// (RFC 5120). Any other topology keeps its number.
func afOf(mt uint32) string {
	switch mt {
	case 0:
		return "IPv4"
	case 2:
		return "IPv6"
	}
	return "MT" + strconv.Itoa(int(mt))
}
