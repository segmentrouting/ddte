// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package encoders

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/pkg/graph"
	"github.com/segmentrouting/ddte/pkg/solvers"
)

// IANA SRv6 endpoint behaviors for the uSID flavors this encoder uses.
const (
	behaviorUN = 48
	behaviorUA = 57
)

// F3216: a 32-bit block, then 16-bit slots; a carrier holds six of them.
const (
	blockBytes  = 4
	slotBytes   = 2
	maxPerCarry = 6
	// nodeSlot and funcSlot are the byte offsets of a uN's node field and of a
	// uA's function field inside a SID.
	nodeSlot = 4
	funcSlot = 6
)

// Exactness says how exactly the routers must follow the path.
type Exactness int

const (
	// ExactNone is natural routing: the routers' choice among equal-cost
	// paths is fine as long as it satisfies the constraints.
	ExactNone Exactness = iota
	// ExactReservation is a bandwidth reservation: it sits on one link, so
	// each segment must be the only shortest path and cross no parallel link.
	// A uA, where needed, is the protected one.
	ExactReservation
	// ExactCompliance is a compliance constraint such as sovereignty: each
	// segment must be the only shortest path, and a uA is the unprotected one,
	// because a repair detour could break the constraint.
	ExactCompliance
)

// Kind is the kind of a SID.
type Kind int

const (
	// KindUN is a node SID: the routers forward to the node over their shortest paths.
	KindUN Kind = iota + 1
	// KindUA is an adjacency SID: one named link, taken by the node that owns it.
	KindUA
)

// SID is one segment of the path.
type SID struct {
	Kind Kind
	// Node is the router the SID belongs to (the owner of a uA's link).
	Node *topologypb.Node
	// Link is the link of a uA.
	Link *topologypb.Link
	// Protected is whether a uA is the locally protected one.
	Protected bool
	// Address is the full SID as advertised.
	Address netip.Addr
}

// Carrier is one outer destination address holding up to six SIDs of one algorithm.
type Carrier struct {
	Algorithm uint32
	SIDs      []SID
	// Address is the packed carrier.
	Address netip.Addr
}

// Result is an encoded path.
type Result struct {
	Carriers []Carrier
	// SRHSegments is how many segments the SRH must carry: every carrier after
	// the first, which goes in the outer destination address. Zero means no SRH.
	SRHSegments uint32
}

// SIDs returns every SID in order.
func (r Result) SIDs() []SID {
	var out []SID
	for _, c := range r.Carriers {
		out = append(out, c.SIDs...)
	}
	return out
}

// CapabilityError means the path can be encoded, but not with what the
// endpoint declared. The path is never shortened to fit.
type CapabilityError struct {
	// Reason says what is missing.
	Reason string
	// RequiredSIDDepth is the SRH depth the encoding needs, if that is the problem.
	RequiredSIDDepth uint32
}

func (e *CapabilityError) Error() string { return "capability insufficient: " + e.Reason }

// ErrNoSID means the topology does not advertise a SID the path needs.
var ErrNoSID = errors.New("the topology advertises no SID for the path")

// Input is what the encoder needs.
type Input struct {
	// Native is the topology the routers forward by: the algorithm's own, with
	// no constraints. Constrained is the topology the request's constraints
	// leave, which the path was computed in. Both share router indexes.
	Native, Constrained *graph.Topology
	Path                solvers.Path
	Algorithm           uint32
	Exact               Exactness
	// Capabilities are the headend's declared capabilities.
	Capabilities *commonpb.Capabilities
}

// segment holds the facts about taking a uN from position i to position j.
type segment struct{ feasible bool }

// EncodeUSID encodes the path.
func EncodeUSID(in Input) (Result, error) {
	nodes := in.Path.Nodes()
	if len(nodes) < 2 {
		return Result{}, errors.New("a path of no hops needs no encoding")
	}
	modes := modesOf(in.Capabilities)
	e := &encoder{in: in, nodes: nodes}
	if err := e.facts(); err != nil {
		return Result{}, err
	}
	picks, ok := e.plan(modes.un, modes.ua)
	if !ok {
		// Is it only the headend's modes that stand in the way?
		if _, encodable := e.plan(true, true); encodable {
			return Result{}, &CapabilityError{Reason: "the only encoding of this path needs a uSID mode the headend does not declare"}
		}
		return Result{}, ErrNoSID
	}
	sids, err := e.sids(picks)
	if err != nil {
		return Result{}, err
	}
	return pack(in, sids)
}

type modes struct{ un, ua bool }

// modesOf reads the declared modes. A headend that declares none is taken to
// support both, so a caller that has not filled in capabilities is not refused.
func modesOf(c *commonpb.Capabilities) modes {
	if len(c.GetUsidModes()) == 0 {
		return modes{un: true, ua: true}
	}
	var m modes
	for _, x := range c.GetUsidModes() {
		switch x {
		case commonpb.UsidMode_USID_MODE_UN:
			m.un = true
		case commonpb.UsidMode_USID_MODE_UA:
			m.ua = true
		}
	}
	return m
}

type encoder struct {
	in    Input
	nodes []int
	// seg[i][j] for i < j: whether a uN to position j, used at position i,
	// reproduces the path.
	seg [][]segment
	// hop[i] is the link taken from position i to i+1.
	hop []*topologypb.Link
}

// facts computes, for every pair of positions on the path, whether a uN
// reproduces the path between them. A uN segment is safe only if the path is a
// shortest path between its ends in the algorithm's own topology and metric,
// and every equal-cost shortest path also survives the request's constraints,
// because a router forwards a uN it does not own over all of them. When the
// path must be exact it must also be the only shortest path and cross no pair
// of routers joined by parallel links.
func (e *encoder) facts() error {
	n := len(e.nodes)
	native := e.in.Native
	kept := map[*topologypb.Link]bool{}
	for _, ed := range e.in.Constrained.Edges() {
		kept[ed.Link] = true
	}
	parallel := make([]bool, n-1)
	cost := make([]uint64, n-1)
	e.hop = make([]*topologypb.Link, n-1)
	for i, h := range e.in.Path.Hops {
		e.hop[i] = h.Link
		found := false
		count := 0
		for _, ed := range native.Out(h.From) {
			if ed.To == h.To {
				count++
			}
			if ed.Link == h.Link {
				cost[i], found = ed.Cost, true
			}
		}
		if !found {
			return fmt.Errorf("link %s is not in the algorithm's own topology", h.Link.Key)
		}
		parallel[i] = count > 1
	}
	exact := e.in.Exact != ExactNone
	e.seg = make([][]segment, n)
	for i := 0; i < n; i++ {
		e.seg[i] = make([]segment, n)
		var along uint64
		crosses := false
		for j := i + 1; j < n; j++ {
			along += cost[j-1]
			crosses = crosses || parallel[j-1]
			dag := solvers.ShortestDAG(native, e.nodes[i], e.nodes[j])
			ok := dag.Reachable() && dag.Cost == along
			for _, ed := range dag.Edges() {
				ok = ok && kept[ed.Link]
			}
			if exact {
				ok = ok && dag.Unique() && !crosses
			}
			e.seg[i][j] = segment{feasible: ok}
		}
	}
	return nil
}

// pick is one SID chosen: a uN to position to, or the uA of the hop to-1 to to.
type pick struct {
	kind Kind
	to   int
}

// plan finds the fewest SIDs: a uN to a later position when it reproduces the
// path, a uA across a single hop that no uN segment can express (or any hop, if
// the headend declares no uN mode). Among
// encodings with the same number of SIDs it takes the one whose routers sort
// first (rule 10).
func (e *encoder) plan(unOK, uaOK bool) ([]pick, bool) {
	n := len(e.nodes)
	best := make([][]pick, n)
	have := make([]bool, n)
	have[0] = true
	for j := 1; j < n; j++ {
		for i := 0; i < j; i++ {
			if !have[i] {
				continue
			}
			var p pick
			switch {
			case unOK && e.seg[i][j].feasible:
				p = pick{KindUN, j}
			case uaOK && j == i+1:
				p = pick{KindUA, j}
			default:
				continue
			}
			cand := append(slices.Clone(best[i]), p)
			if !have[j] || e.better(cand, best[j]) {
				best[j], have[j] = cand, true
			}
		}
	}
	return best[n-1], have[n-1]
}

func (e *encoder) better(a, b []pick) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	for i := range a {
		if a[i] == b[i] {
			continue
		}
		// Same position reached by the same previous picks means the same kind,
		// so the first difference is a different router.
		return graph.NodeLess(e.in.Constrained.Node(e.nodes[a[i].to]), e.in.Constrained.Node(e.nodes[b[i].to]))
	}
	return false
}

// sids looks up the advertised SID of every pick.
func (e *encoder) sids(picks []pick) ([]SID, error) {
	var out []SID
	protected := e.in.Exact != ExactCompliance
	for _, p := range picks {
		switch p.kind {
		case KindUN:
			n := e.in.Constrained.Node(e.nodes[p.to])
			s := findNodeSID(n, e.in.Algorithm)
			if s == nil {
				return nil, fmt.Errorf("%w: no uN for %s in algorithm %d", ErrNoSID, n.Name, e.in.Algorithm)
			}
			a, err := netip.ParseAddr(s.Sid)
			if err != nil {
				return nil, fmt.Errorf("uN of %s: %w", n.Name, err)
			}
			out = append(out, SID{Kind: KindUN, Node: n, Address: a})
		case KindUA:
			l := e.hop[p.to-1]
			s := findAdjSID(l, e.in.Algorithm, protected)
			if s == nil {
				return nil, fmt.Errorf("%w: no uA (protected=%t) on link %s in algorithm %d", ErrNoSID, protected, l.Key, e.in.Algorithm)
			}
			a, err := netip.ParseAddr(s.Sid)
			if err != nil {
				return nil, fmt.Errorf("uA on %s: %w", l.Key, err)
			}
			out = append(out, SID{Kind: KindUA, Node: e.in.Constrained.Node(e.nodes[p.to-1]), Link: l, Protected: protected, Address: a})
		}
	}
	return out, nil
}

func findNodeSID(n *topologypb.Node, algo uint32) *topologypb.Srv6Sid {
	for _, s := range n.NodeSids {
		if s.Algorithm == algo && s.EndpointBehavior == behaviorUN {
			return s
		}
	}
	return nil
}

func findAdjSID(l *topologypb.Link, algo uint32, protected bool) *topologypb.Srv6Sid {
	for _, s := range l.EndxSids {
		if s.Algorithm == algo && s.EndpointBehavior == behaviorUA && s.Backup == protected {
			return s
		}
	}
	return nil
}

// pack puts the SIDs into carriers of up to six, checks them against the
// headend's capabilities, and computes the carrier addresses.
func pack(in Input, sids []SID) (Result, error) {
	if f := in.Capabilities.GetUsidFormat(); f != nil && (f.LocatorBlockLength != 32 || f.LocatorNodeLength != 16) {
		return Result{}, &CapabilityError{Reason: "the headend builds a uSID format other than F3216"}
	}
	var r Result
	for chunk := range slices.Chunk(sids, maxPerCarry) {
		c, err := carrier(in.Algorithm, chunk)
		if err != nil {
			return Result{}, err
		}
		r.Carriers = append(r.Carriers, c)
	}
	if len(r.Carriers) > 1 {
		r.SRHSegments = uint32(len(r.Carriers) - 1)
		if r.SRHSegments > in.Capabilities.GetMaxSidDepth() {
			return Result{}, &CapabilityError{
				Reason:           fmt.Sprintf("the encoding needs %d carriers, so an SRH of %d segments; the headend allows %d", len(r.Carriers), r.SRHSegments, in.Capabilities.GetMaxSidDepth()),
				RequiredSIDDepth: r.SRHSegments,
			}
		}
	}
	return r, nil
}

// carrier packs SIDs into one address: the algorithm's block, then one slot per
// SID (a uN's node field, a uA's function field), the rest zero.
func carrier(algo uint32, sids []SID) (Carrier, error) {
	var addr [16]byte
	var block [blockBytes]byte
	for i, s := range sids {
		b := s.Address.As16()
		if i == 0 {
			copy(block[:], b[:blockBytes])
		} else if !slices.Equal(block[:], b[:blockBytes]) {
			return Carrier{}, fmt.Errorf("SIDs in one carrier come from different blocks: %s and %s (one carrier, one algorithm)", s.Address, sids[0].Address)
		}
		off := nodeSlot
		if s.Kind == KindUA {
			off = funcSlot
		}
		at := blockBytes + i*slotBytes
		addr[at], addr[at+1] = b[off], b[off+1]
	}
	copy(addr[:blockBytes], block[:])
	return Carrier{Algorithm: algo, SIDs: sids, Address: netip.AddrFrom16(addr)}, nil
}
