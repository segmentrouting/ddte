// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package generator

import (
	"bytes"
	"crypto/md5" //nolint:gosec // GoBMP names routers and nodes by MD5 hex; this is a name, not security.
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/segmentrouting/ddte/internal/dataset"
)

const (
	isisL2     = 2 // GoBMP protocol_id for IS-IS Level 2
	mtIPv4     = 0
	mtIPv6     = 2
	behaviorUN = 48 // End with NEXT-CSID, as in the recorded dataset
	behaviorUA = 57 // End.X with NEXT-CSID
	maxNodes   = 9999
)

// Dataset is a generated dataset: JSON Lines messages per GoBMP topic, and
// the manifest that describes what a correct load of it produces.
type Dataset struct {
	Messages map[string][][]byte
	Manifest dataset.Manifest
}

// node is a router with the identifiers derived from its position.
type node struct {
	name     string
	id       int // 1-based position in sorted order
	igpID    string
	routerID netip.Addr
	hash     string
	nextLink int            // next local link ID to hand out
	linkIDs  map[string]int // interface name to local link ID
}

type gen struct {
	p     *Params
	t     *Topology
	nodes map[string]*node
	algos []int
	ts    time.Time
	out   map[string][][]byte
	err   error
}

// Generate builds the dataset for t. The output depends only on t and p: it
// uses no clock and no randomness, so regenerating gives identical bytes.
func Generate(t *Topology, p *Params) (*Dataset, error) {
	if err := t.validate(); err != nil {
		return nil, err
	}
	if len(t.Nodes) > maxNodes {
		return nil, fmt.Errorf("%d nodes is more than the %d the identifier scheme supports", len(t.Nodes), maxNodes)
	}
	if len(t.Links) > 1<<14 {
		return nil, fmt.Errorf("%d links is more than the %d the addressing scheme supports", len(t.Links), 1<<14)
	}
	links, err := p.linkParams(t)
	if err != nil {
		return nil, err
	}
	g := &gen{p: p, t: t, nodes: map[string]*node{}, algos: p.algorithms(), ts: p.Timestamp, out: map[string][][]byte{}}
	for i, n := range t.Nodes {
		id := i + 1
		g.nodes[n] = &node{
			name: n, id: id, igpID: fmt.Sprintf("0000.0000.%04d", id),
			routerID: netip.AddrFrom4([4]byte{10, 0, byte(id >> 8), byte(id)}),
			hash:     md5hex(fmt.Sprintf("node/0/0000.0000.%04d", id)),
			nextLink: 1, linkIDs: map[string]int{},
		}
	}
	if err := g.assignLinkIDs(); err != nil {
		return nil, err
	}
	for _, name := range t.Nodes {
		g.nodeMessages(g.nodes[name])
	}
	for i, l := range t.Links {
		g.linkMessages(i, l, links[i])
	}
	for _, name := range t.Nodes {
		g.sidMessages(g.nodes[name])
	}
	if err := g.stubMessages(); err != nil {
		return nil, err
	}
	if g.err != nil {
		return nil, g.err
	}
	for _, tp := range dataset.Topics() {
		if g.out[tp.Name] == nil {
			g.out[tp.Name] = [][]byte{} // topics the generator does not model are empty files
		}
	}
	return &Dataset{Messages: g.out, Manifest: g.manifest(links)}, nil
}

// stubMessages has each host's router advertise the host's network.
func (g *gen) stubMessages() error {
	plan, err := BuildPlan(g.t, g.p)
	if err != nil {
		return err
	}
	for _, h := range plan.Hosts {
		m := *g.p.Defaults.Metric
		g.prefix(g.nodes[h.Router], h.Network.Addr().String(), h.Network.Bits(), &mtLink{MT: mtIPv6}, &m, nil)
	}
	return nil
}

// assignLinkIDs gives each interface a local link ID, in the order the
// topology file first uses it.
func (g *gen) assignLinkIDs() error {
	for _, l := range g.t.Links {
		for _, e := range [][2]string{{l.A, l.AIf}, {l.B, l.BIf}} {
			n, ok := g.nodes[e[0]]
			if !ok {
				return fmt.Errorf("link uses unknown node %q", e[0])
			}
			n.linkIDs[e[1]] = n.nextLink
			n.nextLink++
			if n.nextLink > 0x1000 {
				return fmt.Errorf("node %s has more than %d links", n.name, 0x1000-1)
			}
		}
	}
	return nil
}

func (g *gen) emit(topic string, msg any) {
	b, err := json.Marshal(msg)
	if err != nil && g.err == nil {
		g.err = err
	}
	g.out[topic] = append(g.out[topic], b)
}

// header returns the common fields for a message reported by n, and advances
// the timestamp by one microsecond.
func (g *gen) header(n *node) header {
	ts := g.ts
	g.ts = g.ts.Add(time.Microsecond)
	return header{
		Action: "add", RouterHash: md5hex("router/192.0.2.1"), RouterIP: "192.0.2.1",
		PeerHash: md5hex("peer/" + n.routerID.String()), PeerIP: n.routerID.String(),
		PeerASN: g.p.ASN, Timestamp: ts.UTC().Format(time.RFC3339Nano),
	}
}

func (g *gen) nodeMessages(n *node) {
	algs := []int{0, 1}
	var defs []flexAlgo
	for _, a := range g.p.Algorithms {
		algs = append(algs, a.ID)
		defs = append(defs, flexAlgo{FlexAlgo: a.ID, MetricType: a.MetricType, Calculation: a.Calculation,
			Priority: a.Priority, SubTLV: flexSubTLV{IncludeAny: a.IncludeAny}})
	}
	g.emit("ls_node", nodeMsg{
		header: g.header(n), IGPRouterID: n.igpID, RouterID: n.routerID.String(), ASN: g.p.ASN,
		MT:     []mtNode{{MT: mtIPv4}, {MT: mtIPv6}},
		AreaID: g.p.IsisArea, Protocol: "IS-IS Level 2", ProtocolID: isisL2, Name: n.name,
		SRAlgorithm: algs, NodeMSD: []msd{{Type: 1, Value: g.p.MSD}}, FlexAlgo: defs,
	})
	g.prefix(n, n.routerID.String(), 32, nil, nil, nil)
	lo6 := g.sidAddr(n, 0, 1)
	g.prefix(n, lo6.String(), 128, &mtLink{MT: mtIPv6}, nil, nil)
	for k, a := range g.algos {
		loc := g.sidAddr(n, k, 0)
		g.prefix(n, loc.String(), 48, &mtLink{MT: mtIPv6}, nil, &srv6Locator{Algo: a, Metric: 1})
	}
}

// prefix emits one ls_prefix message.
func (g *gen) prefix(n *node, addr string, length int, mt *mtLink, metric *uint32, loc *srv6Locator) {
	g.emit("ls_prefix", prefixMsg{
		header: g.header(n), IGPRouterID: n.igpID, ProtocolID: isisL2, Protocol: "IS-IS Level 2", AreaID: "0",
		Nexthop: n.routerID.String(), LocalNodeHash: n.hash, MT: mt, Prefix: addr, PrefixLen: length,
		PrefixMetric: metric, Attr: prefixAttr{Flags: prefixFlags{N: length == 32 || length == 128}}, Locator: loc,
	})
}

// sidAddr builds <block>:<k>:<node id>:... with the node id's decimal digits
// read as hex, the way the recorded dataset writes it (xrd15 is fc00:0:15::).
// A function of 0xe000 or more is a uA function and sits in the group after the
// node; a smaller one is the last group, so fn 0 is the uN locator and fn 1 the
// node's IPv6 loopback.
func (g *gen) sidAddr(n *node, k int, fn uint16) netip.Addr {
	var a [16]byte
	binary.BigEndian.PutUint16(a[0:], mustHex16(g.p.SIDBlock))
	binary.BigEndian.PutUint16(a[2:], uint16(k))
	binary.BigEndian.PutUint16(a[4:], mustHex16(fmt.Sprint(n.id)))
	if fn >= 0xe000 {
		binary.BigEndian.PutUint16(a[6:], fn)
	} else {
		binary.BigEndian.PutUint16(a[14:], fn)
	}
	return netip.AddrFrom16(a)
}

func (g *gen) sidMessages(n *node) {
	for k, a := range g.algos {
		g.emit("ls_srv6_sid", sidMsg{
			header: g.header(n), IGPRouterID: n.igpID, LocalNodeASN: g.p.ASN, ProtocolID: isisL2,
			Protocol: "IS-IS Level 2", Nexthop: n.routerID.String(), LocalNodeHash: n.hash,
			MT: &mtLink{MT: mtIPv6}, SID: g.sidAddr(n, k, 0).String(),
			Behavior:  sidBehavior{Algo: a, Behavior: behaviorUN},
			Structure: sidStructure{ArgLength: 80, BlockLength: 32, NodeLength: 16},
		})
	}
}

// linkMessages emits, for both directions, the MT0 and MT2 ls_link messages,
// and each end's point-to-point prefixes.
func (g *gen) linkMessages(idx int, l Link, lp LinkParams) {
	a, b := g.nodes[l.A], g.nodes[l.B]
	v4, v6 := linkAddrs(idx + 1)

	metric := *lp.Metric
	for _, mt := range []int{mtIPv4, mtIPv6} {
		for dir, ends := range [2][2]*node{{a, b}, {b, a}} {
			local, remote := ends[0], ends[1]
			lifc, rifc := l.AIf, l.BIf
			if dir == 1 {
				lifc, rifc = l.BIf, l.AIf
			}
			m := linkMsg{
				header: g.header(local), IGPRouterID: local.igpID, RouterID: local.routerID.String(),
				Protocol: "IS-IS Level 2", ProtocolID: isisL2, AreaID: "0", Nexthop: local.routerID.String(),
				LocalLinkID: local.linkIDs[lifc], RemoteLinkID: remote.linkIDs[rifc],
				IGPMetric: metric, RemoteNodeHash: remote.hash, LocalNodeHash: local.hash,
				RemoteIGPID: remote.igpID, RemoteRouterID: remote.routerID.String(),
				LocalNodeASN: g.p.ASN, RemoteNodeASN: g.p.ASN,
			}
			if lp.BandwidthBPS != nil {
				kbps := *lp.BandwidthBPS / 1000
				m.MaxLinkBWKbps = &kbps
			}
			if mt == mtIPv4 {
				m.LocalLinkIP, m.RemoteLinkIP = v4[dir].String(), v4[1-dir].String()
			} else {
				m.MT = &mtLink{MT: mtIPv6}
				m.LocalLinkIP, m.RemoteLinkIP = v6[dir].String(), v6[1-dir].String()
				m.EndX = g.endX(local, m.LocalLinkID)
			}
			if !lp.NoDelay && lp.DelayUS != nil {
				d := *lp.DelayUS
				m.Delay, m.DelayMinMax = &d, []uint32{d, d}
			}
			m.ASLA = linkASLA(m.Delay, lp.Affinity)
			g.emit("ls_link", m)
		}
	}
	// Each end advertises the link's subnet.
	for _, e := range [2]*node{a, b} {
		m := metric
		g.prefix(e, v4[0].String(), 31, nil, &m, nil)
		g.prefix(e, v6[0].String(), 127, &mtLink{MT: mtIPv6}, &m, nil)
	}
}

// endX returns the two uA SIDs per algorithm for a link, one with the B flag
// (eligible for local protection) and one without, as the recorded dataset has.
func (g *gen) endX(local *node, linkID int) []endXSID {
	var out []endXSID
	for k, a := range g.algos {
		for i := 0; i < 2; i++ {
			fn := uint16(0xe000 + 2*(linkID-1) + i)
			out = append(out, endXSID{
				Behavior: behaviorUA, Flags: endXFlags{B: i == 0}, Algorithm: a,
				SID:     g.sidAddr(local, k, fn).String(),
				SubTLVs: []sidStruct{{Type: 1252, Length: 8, BlockLength: 32, NodeLength: 16, FuncLength: 16, ArgLength: 64}},
			})
		}
	}
	return out
}

// linkASLA builds the application-specific link attributes for the Flex-Algo
// application bit (SABM 0x10): delay sub-TLV 1115 when the link has a delay,
// admin group 1088 and extended admin group 1173 when it has an affinity.
// With neither, the link carries no ASLA at all.
func linkASLA(delay *uint32, affinity uint32) []asla {
	var tlvs []aslaTLV
	u32 := func(v ...uint32) string {
		b := make([]byte, 0, 4*len(v))
		for _, x := range v {
			b = binary.BigEndian.AppendUint32(b, x)
		}
		return base64.StdEncoding.EncodeToString(b)
	}
	if affinity != 0 {
		tlvs = append(tlvs, aslaTLV{1088, u32(affinity)})
	}
	if delay != nil {
		tlvs = append(tlvs, aslaTLV{1115, u32(*delay, *delay)})
	}
	if affinity != 0 {
		tlvs = append(tlvs, aslaTLV{1173, u32(affinity)})
	}
	if len(tlvs) == 0 {
		return nil
	}
	return []asla{{SAIBMLength: 4, UDAIBMLen: 4, StdAppBits: "EAAAAA==", UDAppBits: "AAAAAA==", SubTLVs: tlvs}}
}

// manifest computes the expected counts from the topology, not from the
// messages, so that a test comparing it with dataset.ComputeModel checks the
// messages against an independent count.
func (g *gen) manifest(links []LinkParams) dataset.Manifest {
	noDelay := 0
	for _, l := range links {
		if l.NoDelay || l.DelayUS == nil {
			noDelay++
		}
	}
	m := dataset.Manifest{Dataset: g.p.Dataset, Topics: map[string]int{}}
	if m.Dataset == "" {
		m.Dataset = g.t.Name
	}
	for _, tp := range dataset.Topics() {
		m.Topics[tp.Name] = len(g.out[tp.Name])
	}
	sids := map[int]int{}
	for _, a := range g.algos {
		sids[a] = len(g.t.Nodes)
	}
	m.Model = dataset.ModelCounts{
		IGPRouters:            len(g.t.Nodes),
		ISISLinks:             dataset.LinkCounts{MT0: 2 * len(g.t.Links), MT2: 2 * len(g.t.Links)},
		ISISLinksWithoutDelay: 4 * noDelay, // two directions in each of two topologies
		SRv6SIDsByAlgorithm:   sids,
	}
	return m
}

// Write writes the dataset under dir: gobmp/ with one JSON Lines file per
// topic, and manifest.yaml.
func (d *Dataset) Write(dir string) error {
	gobmp := filepath.Join(dir, "gobmp")
	if err := os.MkdirAll(gobmp, 0o755); err != nil {
		return err
	}
	for _, tp := range dataset.Topics() {
		var buf bytes.Buffer
		for _, m := range d.Messages[tp.Name] {
			buf.Write(m)
			buf.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(gobmp, dataset.FileName(tp.Name)), buf.Bytes(), 0o644); err != nil {
			return err
		}
	}
	var y bytes.Buffer
	enc := yaml.NewEncoder(&y)
	enc.SetIndent(2)
	if err := enc.Encode(d.Manifest); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	head := "# SPDX-License-Identifier: Apache-2.0\n# Copyright 2026 The DDTE Authors\n#\n" +
		"# Generated by lab/tools/gendataset from the topology and params files in this\n" +
		"# directory. The counts are computed from the topology, not from the messages.\n\n"
	return os.WriteFile(filepath.Join(dir, "manifest.yaml"), append([]byte(head), y.Bytes()...), 0o644)
}

func md5hex(s string) string {
	h := md5.Sum([]byte(s)) //nolint:gosec // see import
	return hex.EncodeToString(h[:])
}

func mustHex16(s string) uint16 {
	var v uint16
	if _, err := fmt.Sscanf(s, "%x", &v); err != nil {
		panic(fmt.Sprintf("generator: %q is not hex: %v", s, err)) // validated before use
	}
	return v
}
