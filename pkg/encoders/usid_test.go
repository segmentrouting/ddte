// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package encoders_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/pkg/encoders"
	"github.com/segmentrouting/ddte/pkg/graph"
	"github.com/segmentrouting/ddte/pkg/solvers"
)

func u32(v uint32) *uint32 { return &v }

// A chain r0 - r1 - ... - rN where every hop has two parallel links: "cheap"
// (cost 1) and "dear" (cost 5). Natural routing takes the cheap ones; a
// constraint that removes them forces the dear ones, which no uN can express.
func chain(t *testing.T, hops int) (native *graph.Topology) {
	t.Helper()
	var els []*topologypb.Element
	for i := 0; i <= hops; i++ {
		key := fmt.Sprintf("r%02d", i)
		els = append(els, &topologypb.Element{Kind: &topologypb.Element_Node{Node: &topologypb.Node{
			Key: key, Name: key, IgpRouterId: key,
			NodeSids: []*topologypb.Srv6Sid{{Sid: fmt.Sprintf("fc00:0:%x::", i+1), EndpointBehavior: 48}},
		}}})
	}
	for i := 0; i < hops; i++ {
		for k, cost := range []uint32{1, 5} {
			name := []string{"cheap", "dear"}[k]
			sid := func(protected bool, f int) *topologypb.Srv6Sid {
				return &topologypb.Srv6Sid{Sid: fmt.Sprintf("fc00:0:%x:%x::", i+1, f), EndpointBehavior: 57, Backup: protected}
			}
			els = append(els, &topologypb.Element{Kind: &topologypb.Element_Link{Link: &topologypb.Link{
				Key: fmt.Sprintf("%s-%d", name, i), LocalNodeKey: fmt.Sprintf("r%02d", i), RemoteNodeKey: fmt.Sprintf("r%02d", i+1),
				MtId: 2, IgpMetric: cost, LocalLinkId: u32(uint32(k)), RemoteLinkId: u32(0),
				EndxSids: []*topologypb.Srv6Sid{sid(true, 0xe000+k*2), sid(false, 0xe001+k*2)},
			}}})
			// The graph uses a link only when its other direction is present too
			// (the two-way check); the back links are dropped below, so the
			// tests see the one-way chain.
			els = append(els, &topologypb.Element{Kind: &topologypb.Element_Link{Link: &topologypb.Link{
				Key: fmt.Sprintf("%s-%d-back", name, i), LocalNodeKey: fmt.Sprintf("r%02d", i+1), RemoteNodeKey: fmt.Sprintf("r%02d", i),
				MtId: 2, IgpMetric: cost, LocalLinkId: u32(0), RemoteLinkId: u32(uint32(k)),
			}}})
		}
	}
	g := graph.New()
	if err := g.Load(1, els); err != nil {
		t.Fatal(err)
	}
	top, err := g.Topology(graph.Selector{MT: 2})
	if err != nil {
		t.Fatal(err)
	}
	return top.Constrain(graph.Constraints{KeepLink: func(l *topologypb.Link) bool { return !strings.HasSuffix(l.Key, "-back") }})
}

func encode(t *testing.T, native *graph.Topology, keep func(*topologypb.Link) bool, exact encoders.Exactness, caps *commonpb.Capabilities) (encoders.Result, error) {
	t.Helper()
	top := native.Constrain(graph.Constraints{KeepLink: keep})
	last := native.Len() - 1
	ps, err := solvers.SPF{}.Solve(context.Background(), top, solvers.Request{Source: 0, Destination: last})
	if err != nil {
		t.Fatal(err)
	}
	return encoders.EncodeUSID(encoders.Input{Native: native, Constrained: top, Path: ps[0], Exact: exact, Capabilities: caps})
}

func all(*topologypb.Link) bool { return true }
func dearOnly(l *topologypb.Link) bool {
	return strings.HasPrefix(l.Key, "dear")
}

var bothModes = &commonpb.Capabilities{UsidModes: []commonpb.UsidMode{commonpb.UsidMode_USID_MODE_UN, commonpb.UsidMode_USID_MODE_UA}}

func TestNaturalPathIsOneUN(t *testing.T) {
	native := chain(t, 5)
	r, err := encode(t, native, all, encoders.ExactNone, bothModes)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Carriers) != 1 || len(r.SIDs()) != 1 || r.SIDs()[0].Kind != encoders.KindUN || r.Carriers[0].Address.String() != "fc00:0:6::" {
		t.Fatalf("result = %+v", r)
	}
}

func TestForcedLinksNeedAUAPerHop(t *testing.T) {
	native := chain(t, 3)
	r, err := encode(t, native, dearOnly, encoders.ExactNone, bothModes)
	if err != nil {
		t.Fatal(err)
	}
	sids := r.SIDs()
	if len(sids) != 3 {
		t.Fatalf("got %d SIDs, want one uA per hop", len(sids))
	}
	for i, s := range sids {
		if s.Kind != encoders.KindUA || !s.Protected || *s.Link.LocalLinkId != 1 || s.Node.Key != fmt.Sprintf("r%02d", i) {
			t.Errorf("SID %d = %+v", i, s)
		}
	}
	// Three uAs, each its function field e002, in the algorithm's block.
	if got := r.Carriers[0].Address.String(); got != "fc00:0:e002:e002:e002::" {
		t.Fatalf("carrier = %s", got)
	}
	// Compliance asks for the unprotected uA.
	r, err = encode(t, native, dearOnly, encoders.ExactCompliance, bothModes)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range r.SIDs() {
		if s.Protected {
			t.Fatal("compliance must use the unprotected uA")
		}
	}
}

func TestPathLongerThanACarrierNeedsAnSRH(t *testing.T) {
	native := chain(t, 8) // eight uAs: a carrier of six and one of two
	caps := func(depth uint32) *commonpb.Capabilities {
		return &commonpb.Capabilities{MaxSidDepth: depth, UsidModes: bothModes.UsidModes}
	}
	r, err := encode(t, native, dearOnly, encoders.ExactNone, caps(1))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Carriers) != 2 || len(r.Carriers[0].SIDs) != 6 || len(r.Carriers[1].SIDs) != 2 || r.SRHSegments != 1 {
		t.Fatalf("carriers = %d (%d, %d), SRH segments %d", len(r.Carriers), len(r.Carriers[0].SIDs), len(r.Carriers[1].SIDs), r.SRHSegments)
	}
	// Never truncated: with no SRH the encoding is refused, and says what it needs.
	_, err = encode(t, native, dearOnly, encoders.ExactNone, caps(0))
	var ce *encoders.CapabilityError
	if !errors.As(err, &ce) || ce.RequiredSIDDepth != 1 {
		t.Fatalf("err = %v, want a CapabilityError requiring depth 1", err)
	}
}

func TestDeclaredModes(t *testing.T) {
	native := chain(t, 3)
	uaOnly := &commonpb.Capabilities{UsidModes: []commonpb.UsidMode{commonpb.UsidMode_USID_MODE_UA}}
	unOnly := &commonpb.Capabilities{UsidModes: []commonpb.UsidMode{commonpb.UsidMode_USID_MODE_UN}}
	var ce *encoders.CapabilityError
	if _, err := encode(t, native, dearOnly, encoders.ExactNone, unOnly); !errors.As(err, &ce) {
		t.Fatalf("a path that needs uAs, headend uN only: %v", err)
	}
	// A natural path needs only a uN. A uA-only headend cannot take it, but can
	// take the path hop by hop, and is never given a uN.
	r, err := encode(t, native, all, encoders.ExactNone, uaOnly)
	if err != nil || len(r.SIDs()) != 3 {
		t.Fatalf("uA-only headend: %v, %+v", err, r)
	}
	for _, s := range r.SIDs() {
		if s.Kind != encoders.KindUA {
			t.Fatal("a uA-only headend was given a uN")
		}
	}
	// Unset modes mean the caller did not say: both are allowed.
	if _, err := encode(t, native, dearOnly, encoders.ExactNone, nil); err != nil {
		t.Fatal(err)
	}
}

func TestOtherUSIDFormatIsRefused(t *testing.T) {
	native := chain(t, 2)
	caps := &commonpb.Capabilities{UsidFormat: &commonpb.SidStructure{LocatorBlockLength: 40, LocatorNodeLength: 24}}
	var ce *encoders.CapabilityError
	if _, err := encode(t, native, all, encoders.ExactNone, caps); !errors.As(err, &ce) {
		t.Fatalf("err = %v", err)
	}
}

func TestMissingSIDIsNotACapabilityProblem(t *testing.T) {
	native := chain(t, 2)
	// Strip the uA SIDs: the path needs them, and the topology has none.
	top := native.Constrain(graph.Constraints{KeepLink: func(l *topologypb.Link) bool {
		if strings.HasPrefix(l.Key, "dear") {
			l.EndxSids = nil
			return true
		}
		return false
	}})
	ps, _ := solvers.SPF{}.Solve(context.Background(), top, solvers.Request{Source: 0, Destination: 2})
	_, err := encoders.EncodeUSID(encoders.Input{Native: native, Constrained: top, Path: ps[0], Capabilities: bothModes})
	if !errors.Is(err, encoders.ErrNoSID) {
		t.Fatalf("err = %v, want ErrNoSID", err)
	}
}

// graphOf builds a topology from "key from>to:cost" specs. Routers are named by
// letter and get uN SIDs fc00:0:<n>::, in order of first appearance; every link
// gets uA SIDs.
func graphOf(t *testing.T, specs ...string) *graph.Topology {
	t.Helper()
	var els []*topologypb.Element
	ids := map[string]int{}
	node := func(n string) {
		if _, ok := ids[n]; ok {
			return
		}
		ids[n] = len(ids) + 1
		els = append(els, &topologypb.Element{Kind: &topologypb.Element_Node{Node: &topologypb.Node{
			Key: n, Name: n, IgpRouterId: n,
			NodeSids: []*topologypb.Srv6Sid{{Sid: fmt.Sprintf("fc00:0:%x::", ids[n]), EndpointBehavior: 48}},
		}}})
	}
	for i, sp := range specs {
		var key, from, to string
		var cost uint32
		if _, err := fmt.Sscanf(strings.NewReplacer(">", " ", ":", " ").Replace(sp), "%s %s %s %d", &key, &from, &to, &cost); err != nil {
			t.Fatal(err)
		}
		node(from)
		node(to)
		els = append(els, &topologypb.Element{Kind: &topologypb.Element_Link{Link: &topologypb.Link{
			Key: key, LocalNodeKey: from, RemoteNodeKey: to, MtId: 2, IgpMetric: cost, LocalLinkId: u32(uint32(i + 1)), RemoteLinkId: u32(0),
			EndxSids: []*topologypb.Srv6Sid{
				{Sid: fmt.Sprintf("fc00:0:%x:%x::", ids[from], 0xe000+2*i), EndpointBehavior: 57, Backup: true},
				{Sid: fmt.Sprintf("fc00:0:%x:%x::", ids[from], 0xe001+2*i), EndpointBehavior: 57},
			},
		}}})
		// The other direction, for the graph's two-way check; dropped below.
		els = append(els, &topologypb.Element{Kind: &topologypb.Element_Link{Link: &topologypb.Link{
			Key: key + "-back", LocalNodeKey: to, RemoteNodeKey: from, MtId: 2, IgpMetric: cost, LocalLinkId: u32(0), RemoteLinkId: u32(uint32(i + 1)),
		}}})
	}
	g := graph.New()
	if err := g.Load(1, els); err != nil {
		t.Fatal(err)
	}
	top, err := g.Topology(graph.Selector{MT: 2})
	if err != nil {
		t.Fatal(err)
	}
	return top.Constrain(graph.Constraints{KeepLink: func(l *topologypb.Link) bool { return !strings.HasSuffix(l.Key, "-back") }})
}

func solveEncode(t *testing.T, native *graph.Topology, from, to string, keep func(*topologypb.Link) bool, exact encoders.Exactness) encoders.Result {
	t.Helper()
	top := native.Constrain(graph.Constraints{KeepLink: keep})
	s, _ := top.Index(from)
	d, _ := top.Index(to)
	ps, err := solvers.SPF{}.Solve(context.Background(), top, solvers.Request{Source: s, Destination: d})
	if err != nil {
		t.Fatal(err)
	}
	r, err := encoders.EncodeUSID(encoders.Input{Native: native, Constrained: top, Path: ps[0], Exact: exact, Capabilities: bothModes})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func nodesOf(r encoders.Result) string {
	var s []string
	for _, x := range r.SIDs() {
		s = append(s, fmt.Sprintf("%d%s", x.Kind, x.Node.Name))
	}
	return strings.Join(s, " ")
}

func TestExactPathsMustBeTheOnlyShortestPathEvenWithoutParallelLinks(t *testing.T) {
	// A diamond: a-b-d and a-c-d cost the same, so a uN to d may take either.
	diamond := graphOf(t, "ab a>b:1", "bd b>d:1", "ac a>c:1", "cd c>d:1")
	natural := solveEncode(t, diamond, "a", "d", all, encoders.ExactNone)
	if len(natural.SIDs()) != 1 {
		t.Fatalf("natural routing is one uN: %v", nodesOf(natural))
	}
	// A reservation sits on one path, so the single uN is not enough: the
	// carrier goes through b (the lower key), then on to d.
	exact := solveEncode(t, diamond, "a", "d", all, encoders.ExactReservation)
	if got := nodesOf(exact); got != "1b 1d" {
		t.Fatalf("exact = %q, want a uN of b, then of d", got)
	}
}

func TestTiesBetweenEqualEncodingsTakeTheLowerRouterFirst(t *testing.T) {
	// The path a-x-y-z. A cheaper a-z link (cost 2 against 3), which the constraint removes, makes a
	// single uN to z wrong. Then [uN x, uN z] and [uN y, uN z] both work; rule 10
	// takes the lower key, x.
	g := graphOf(t, "ax a>x:1", "xy x>y:1", "yz y>z:1", "az a>z:2")
	keep := func(l *topologypb.Link) bool { return l.Key != "az" }
	r := solveEncode(t, g, "a", "z", keep, encoders.ExactNone)
	if got := nodesOf(r); got != "1x 1z" {
		t.Fatalf("got %q, want a uN of x, then of z", got)
	}
}
