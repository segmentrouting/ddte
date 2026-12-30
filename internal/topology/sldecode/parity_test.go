// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sldecode

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/dataset"
	"github.com/segmentrouting/ddte/internal/slapi"
	"github.com/segmentrouting/ddte/internal/topology"
	"github.com/segmentrouting/ddte/internal/topology/gobmp"
	"github.com/segmentrouting/ddte/internal/topology/parity"
)

// gobmpElements normalizes a GoBMP dataset with the platform's decoder.
func gobmpElements(t *testing.T, name string) []*topologypb.Element {
	t.Helper()
	n := gobmp.New(nil)
	for _, tp := range dataset.Topics() {
		err := dataset.EachMessage(filepath.Join("..", "..", "..", "lab", "datasets", name, "gobmp", dataset.FileName(tp.Name)), func(b []byte) error {
			_, err := n.Apply(topology.Message{Topic: tp.Name, Payload: append([]byte(nil), b...)})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return n.Elements()
}

// slElements normalizes the first dump of a capture of one router: its
// records up to the first End.
func slElements(t *testing.T, path, router string) []*topologypb.Element {
	t.Helper()
	p := newPlayer(t, router)
	for _, r := range readCapture(t, path) {
		if r.Router != router {
			continue
		}
		p.play(r)
		if r.Kind == slapi.KindEnd {
			break
		}
	}
	return p.d.Elements()
}

func index(els []*topologypb.Element) map[string]*topologypb.Element {
	m := map[string]*topologypb.Element{}
	for _, e := range els {
		m[parity.Key(e)] = e
	}
	return m
}

// view is parity.View for a test.
func view(t testing.TB, e *topologypb.Element) string {
	t.Helper()
	v, err := parity.View(e)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// keyOf is parity.Key.
func keyOf(e *topologypb.Element) string { return parity.Key(e) }

func TestParityWithGoBMP(t *testing.T) {
	gb := index(gobmpElements(t, "srv6-labs-22"))
	sle := index(slElements(t, "srv6-labs-22/slapi/capture-2026-12-22.jsonl", "xrd25"))

	var onlyGB, onlySL, differ []string
	sessionOnly := 0 // what only the GoBMP recording can have: BGP sessions
	for k, e := range gb {
		if _, ok := sle[k]; ok {
			continue
		}
		if p := e.GetBgpPeeringLink(); p != nil && len(p.Sources) == 1 && p.Sources[0] == topologypb.PeeringSource_PEERING_SOURCE_PEER_SESSION {
			sessionOnly++
		} else if e.GetBgpNode() != nil {
			sessionOnly++ // a BGP speaker known only from a session
		} else {
			onlyGB = append(onlyGB, k)
		}
	}
	if sessionOnly != 13 { // 8 session peering links and the 5 speakers they name
		t.Errorf("%d elements only in the recording come from BGP sessions, want 13", sessionOnly)
	}
	for k, e := range sle {
		g, ok := gb[k]
		if !ok {
			onlySL = append(onlySL, k)
			continue
		}
		if a, b := view(t, g), view(t, e); a != b {
			differ = append(differ, fmt.Sprintf("%s\n   gobmp %s\n   slapi %s", k, a, b))
		}
	}
	sort.Strings(onlyGB)
	sort.Strings(onlySL)
	sort.Strings(differ)
	report := func(what string, l []string) {
		if len(l) > 0 {
			n := len(l)
			if n > 5 {
				l = l[:5]
			}
			t.Errorf("%d %s, first:\n%s", n, what, strings.Join(l, "\n"))
		}
	}
	report("elements only in the GoBMP recording", onlyGB)
	report("elements only in the Service Layer capture", onlySL)
	report("elements that differ", differ)
	g, c := count(gobmpElementsList(gb)), count(slElements(t, "srv6-labs-22/slapi/capture-2026-12-22.jsonl", "xrd25"))
	if c.nodes != g.nodes || c.links != g.links || c.prefixes != g.prefixes || c.adverts != g.adverts || c.sids != g.sids {
		t.Errorf("tallies differ: gobmp %+v, slapi %+v", g, c)
	}
	if c.nodes != 17 || c.links != 108 || c.prefixes != 143 || c.adverts != 273 || c.sids != 53 || c.peerings != 4 {
		t.Errorf("slapi tally %+v, want 17 nodes, 108 links, 143 prefixes, 273 advertisements, 53 node SIDs, 4 EPE links", c)
	}
}

func gobmpElementsList(m map[string]*topologypb.Element) []*topologypb.Element {
	var out []*topologypb.Element
	for _, e := range m {
		out = append(out, e)
	}
	return out
}
