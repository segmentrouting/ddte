// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package parity compares two views of one network's topology, the way item 1a
// decided they are compared: by element key, and for each element by the fields
// path computation reads. The Service Layer decoder's parity test uses it, and
// so does the live check that compares a TE agent's graph with the platform's.
package parity

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

// Key names an element by kind and key.
func Key(e *topologypb.Element) string {
	switch k := e.GetKind().(type) {
	case *topologypb.Element_Node:
		return "node " + k.Node.Key
	case *topologypb.Element_Link:
		return "link " + k.Link.Key
	case *topologypb.Element_Prefix:
		return "prefix " + k.Prefix.Key
	case *topologypb.Element_PrefixAdvertisement:
		return "advert " + k.PrefixAdvertisement.Key
	case *topologypb.Element_BgpNode:
		return "bgpnode " + k.BgpNode.Key
	case *topologypb.Element_BgpPeeringLink:
		return "peering " + k.BgpPeeringLink.Key
	}
	return "?"
}

// IGP reports whether an element is one a TE agent's graph holds: an IGP node,
// link, prefix or prefix advertisement. BGP speakers, peering links and BGP
// advertisements are not in it, so a comparison with the platform's topology
// leaves them out.
func IGP(e *topologypb.Element) bool {
	switch k := e.GetKind().(type) {
	case *topologypb.Element_Node, *topologypb.Element_Link, *topologypb.Element_Prefix:
		return true
	case *topologypb.Element_PrefixAdvertisement:
		return k.PrefixAdvertisement.GetIgp() != nil
	}
	return false
}

// View keeps the fields path computation reads and drops the rest, as a
// canonical JSON string. Not compared: link addresses (only the platform's
// decoder reads them per family), the legacy admin group (only GoBMP has it;
// the effective affinity is compared), and the difference between a zero and an
// absent delay variation or prefix metric, which nothing reads, so the two
// sources may differ in sending a zero.
func View(e *topologypb.Element) (string, error) {
	var m proto.Message
	switch k := e.GetKind().(type) {
	case *topologypb.Element_Node:
		m = k.Node
	case *topologypb.Element_Link:
		l := proto.Clone(k.Link).(*topologypb.Link)
		l.LocalIp, l.RemoteIp = "", ""
		for _, a := range l.ApplicationAttributes {
			a.AdminGroup = nil
		}
		if l.DelayVariationUs == nil {
			zero := uint32(0)
			l.DelayVariationUs = &zero
		}
		m = l
	case *topologypb.Element_Prefix:
		m = k.Prefix
	case *topologypb.Element_PrefixAdvertisement:
		a := proto.Clone(k.PrefixAdvertisement).(*topologypb.PrefixAdvertisement)
		if a.Metric == nil {
			zero := uint32(0)
			a.Metric = &zero
		}
		m = a
	case *topologypb.Element_BgpNode:
		m = k.BgpNode
	case *topologypb.Element_BgpPeeringLink:
		// A peering link that a BGP session reports has the session as a
		// source, and the Service Layer has no sessions.
		p := proto.Clone(k.BgpPeeringLink).(*topologypb.BgpPeeringLink)
		p.Sources = nil
		m = p
	default:
		return "", fmt.Errorf("element of kind %T", k)
	}
	raw, err := protojson.Marshal(m)
	if err != nil {
		return "", err
	}
	// protojson output is unstable on purpose; a round trip through the generic
	// decoder sorts the keys.
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", err
	}
	out, err := json.Marshal(v)
	return string(out), err
}

// Report is what differs between two element sets.
type Report struct {
	// OnlyA and OnlyB are element keys one side lacks.
	OnlyA, OnlyB []string
	// Differ lists elements both have whose views differ, with both views.
	Differ []string
	// Same is the number of elements both have with equal views.
	Same int
}

// Empty reports whether the two sets agree.
func (r Report) Empty() bool { return len(r.OnlyA)+len(r.OnlyB)+len(r.Differ) == 0 }

// Compare compares a and b. keep, if not nil, selects the elements to compare
// on both sides.
func Compare(a, b []*topologypb.Element, keep func(*topologypb.Element) bool) (Report, error) {
	index := func(els []*topologypb.Element) map[string]*topologypb.Element {
		m := map[string]*topologypb.Element{}
		for _, e := range els {
			if keep == nil || keep(e) {
				m[Key(e)] = e
			}
		}
		return m
	}
	ia, ib := index(a), index(b)
	var r Report
	for k, ea := range ia {
		eb, ok := ib[k]
		if !ok {
			r.OnlyA = append(r.OnlyA, k)
			continue
		}
		va, err := View(ea)
		if err != nil {
			return r, err
		}
		vb, err := View(eb)
		if err != nil {
			return r, err
		}
		if va != vb {
			r.Differ = append(r.Differ, fmt.Sprintf("%s\n   a %s\n   b %s", k, va, vb))
		} else {
			r.Same++
		}
	}
	for k := range ib {
		if _, ok := ia[k]; !ok {
			r.OnlyB = append(r.OnlyB, k)
		}
	}
	sort.Strings(r.OnlyA)
	sort.Strings(r.OnlyB)
	sort.Strings(r.Differ)
	return r, nil
}

// ReadElements reads elements as JSON: the array that `ddtectl topology show
// -o json` prints, or the object a TE agent's graph dump writes, whose
// "elements" member is that array.
func ReadElements(r io.Reader) ([]*topologypb.Element, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		var obj struct {
			Elements []json.RawMessage `json:"elements"`
		}
		if err2 := json.Unmarshal(raw, &obj); err2 != nil {
			return nil, fmt.Errorf("neither a list of elements nor a dump: %w", err)
		}
		list = obj.Elements
	}
	out := make([]*topologypb.Element, 0, len(list))
	for i, item := range list {
		e := &topologypb.Element{}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(item, e); err != nil {
			return nil, fmt.Errorf("element %d: %w", i, err)
		}
		out = append(out, e)
	}
	return out, nil
}
