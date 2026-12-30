// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sldecode

import (
	"fmt"
	"sort"
	"testing"
	"time"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/slapi"
	"github.com/segmentrouting/ddte/internal/topology"
)

// Keys of the elements of the DDTE 7-node lab, which the capture's README
// describes: routers r01 to r07 have system IDs 0000.0000.0001 to 0007.
func sys(r int) string { return fmt.Sprintf("0000.0000.%04d", r) }

func nodeEl(r int) string { return "node " + topology.NodeKey(0, sys(r)) }

// linkEl names the link from router a (interface IDs aid) to router b (bid) in
// an MT.
func linkEl(mt uint32, a, aid, b, bid int) string {
	return "link " + topology.LinkKey(0, mt, topology.NodeKey(0, sys(a)), fmt.Sprintf("id%d", aid), topology.NodeKey(0, sys(b)), fmt.Sprintf("id%d", bid))
}

func prefixEl(p string, length uint32) string { return "prefix " + topology.PrefixKey(p, length, "") }

func advertEl(p string, length uint32, r int) string {
	return "advert " + topology.AdvertisementKey(topology.PrefixKey(p, length, ""), topology.NodeKey(0, sys(r)), "isis-l2")
}

// views maps every element to its comparable view.
func views(t *testing.T, els []*topologypb.Element) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, e := range els {
		m[keyOf(e)] = view(t, e)
	}
	return m
}

func diff(base, cur map[string]string) (gone, changed, added []string) {
	for k, v := range base {
		if cv, ok := cur[k]; !ok {
			gone = append(gone, k)
		} else if cv != v {
			changed = append(changed, k)
		}
	}
	for k := range cur {
		if _, ok := base[k]; !ok {
			added = append(added, k)
		}
	}
	sort.Strings(gone)
	sort.Strings(changed)
	sort.Strings(added)
	return
}

func sorted(l ...string) []string { sort.Strings(l); return l }

// TestTheSevenNodeCaptureEventByEvent replays the capture of r05 and r06 in
// order, as two sources, and after each event of the README's timeline checks
// what the topology lost and changed against the state after the first dump.
func TestTheSevenNodeCaptureEventByEvent(t *testing.T) {
	recs := readCapture(t, "ddte-7-node-xrd/slapi/capture.jsonl")
	p := newPlayer(t, "r05", "r06")

	r03r04 := []string{linkEl(0, 3, 5, 4, 3), linkEl(2, 3, 5, 4, 3)}
	r04r03 := []string{linkEl(0, 4, 3, 3, 5), linkEl(2, 4, 3, 3, 5)}
	r03Adverts := func(extra ...string) []string { // r03's advertisements of its p2p prefixes to r04
		return append([]string{advertEl("10.1.1.4", 31, 3), advertEl("2001:db8:1:1::4", 127, 3)}, extra...)
	}
	r03Links := []string{ // every link that ends at r03, in both MTs
		linkEl(0, 3, 4, 2, 5), linkEl(2, 3, 4, 2, 5), linkEl(0, 2, 5, 3, 4), linkEl(2, 2, 5, 3, 4),
		linkEl(0, 3, 5, 4, 3), linkEl(2, 3, 5, 4, 3), linkEl(0, 4, 3, 3, 5), linkEl(2, 4, 3, 3, 5),
	}
	r03Everything := append(append([]string{nodeEl(3),
		prefixEl("10.0.0.3", 32), prefixEl("fc00:0:3::", 48), prefixEl("fc00:0:3::1", 128), prefixEl("fc00:1:3::", 48), prefixEl("fc00:2:3::", 48),
		advertEl("10.0.0.3", 32, 3), advertEl("10.1.1.2", 31, 3), advertEl("10.1.1.4", 31, 3),
		advertEl("2001:db8:1:1::2", 127, 3), advertEl("2001:db8:1:1::4", 127, 3),
		advertEl("fc00:0:3::", 48, 3), advertEl("fc00:0:3::1", 128, 3), advertEl("fc00:1:3::", 48, 3), advertEl("fc00:2:3::", 48, 3),
	}, r03Links...), []string{}...)
	r07Hosts := []string{prefixEl("10.107.1.0", 24), prefixEl("fc00:0:107:1::", 64), advertEl("10.107.1.0", 24, 7), advertEl("fc00:0:107:1::", 64, 7)}

	checkpoints := []struct {
		name  string
		at    string // just after the event's last message, on both routers
		gone  []string
		moved []string
		tally tally
	}{
		{"both routers dumped", "04:14:21", nil, nil, tally{nodes: 7, links: 40, prefixes: 59, adverts: 79, sids: 21}},
		{"link r03 to r04 down, the r03 side", "04:15:42", append(append([]string{}, r03r04...), r03Adverts()...), nil, tally{nodes: 7, links: 38, prefixes: 59, adverts: 77, sids: 21}},
		{"the r04 side goes 25.7 s later", "04:16:07", append(append(append([]string{}, r03r04...), r04r03...), r03Adverts()...), nil, tally{nodes: 7, links: 36, prefixes: 59, adverts: 77, sids: 21}},
		{"the link back up", "04:16:25", nil, nil, tally{nodes: 7, links: 40, prefixes: 59, adverts: 79, sids: 21}},
		{"prefixes of r07 down", "04:16:54", r07Hosts, nil, tally{nodes: 7, links: 40, prefixes: 57, adverts: 77, sids: 21}},
		{"prefixes of r07 up", "04:17:16", nil, nil, tally{nodes: 7, links: 40, prefixes: 59, adverts: 79, sids: 21}},
		{"SID fc00:2:3:: removed", "04:17:56", []string{prefixEl("fc00:2:3::", 48), advertEl("fc00:2:3::", 48, 3)},
			[]string{nodeEl(3), linkEl(2, 3, 4, 2, 5), linkEl(2, 3, 5, 4, 3)}, tally{nodes: 7, links: 40, prefixes: 58, adverts: 78, sids: 20}},
		{"SID fc00:2:3:: back", "04:18:10", nil, nil, tally{nodes: 7, links: 40, prefixes: 59, adverts: 79, sids: 21}},
		{"link r02 to r03 down, the r02 side", "04:19:43", []string{linkEl(0, 2, 5, 3, 4), linkEl(2, 2, 5, 3, 4)}, nil, tally{nodes: 7, links: 38, prefixes: 59, adverts: 79, sids: 21}},
		{"node r03 removed", "04:19:47", r03Everything, nil, tally{nodes: 6, links: 32, prefixes: 54, adverts: 70, sids: 18}},
		{"node r03 back", "04:21:00", nil, nil, tally{nodes: 7, links: 40, prefixes: 59, adverts: 79, sids: 21}},
	}

	var base map[string]string
	i := 0
	for _, cp := range checkpoints {
		at, err := time.Parse("2006-01-02 15:04:05", "2026-12-30 "+cp.at)
		if err != nil {
			t.Fatal(err)
		}
		for ; i < len(recs) && recs[i].Time.Before(at); i++ {
			p.play(recs[i])
		}
		cur := views(t, p.d.Elements())
		if base == nil {
			base = cur
		}
		gone, changed, added := diff(base, cur)
		if fmt.Sprint(gone) != fmt.Sprint(sorted(cp.gone...)) || fmt.Sprint(changed) != fmt.Sprint(sorted(cp.moved...)) || len(added) != 0 {
			t.Errorf("%s (%s): gone %v, changed %v, added %v\n want gone %v, changed %v", cp.name, cp.at, gone, changed, added, sorted(cp.gone...), sorted(cp.moved...))
		}
		if got := count(p.d.Elements()); got != cp.tally {
			t.Errorf("%s (%s): tally %+v, want %+v", cp.name, cp.at, got, cp.tally)
		}
	}
	if i < len(recs) {
		for _, r := range recs[i:] {
			if r.Kind == slapi.KindData {
				t.Errorf("records after the last checkpoint: %v at %v", r.Kind, r.Time)
				break
			}
		}
	}
	if c := p.d.Counts(); len(c) != 0 {
		t.Errorf("entries left out: %v", c)
	}
}

// The two routers' streams are the same events, so each alone gives the same
// topology as both together.
func TestEachRouterAloneGivesTheTopologyOfBoth(t *testing.T) {
	recs := readCapture(t, "ddte-7-node-xrd/slapi/capture.jsonl")
	final := func(routers ...string) map[string]string {
		p := newPlayer(t, routers...)
		for _, r := range recs {
			for _, want := range routers {
				if r.Router == want {
					p.play(r)
				}
			}
		}
		return views(t, p.d.Elements())
	}
	both := final("r05", "r06")
	for _, r := range []string{"r05", "r06"} {
		if gone, changed, added := diff(both, final(r)); len(gone)+len(changed)+len(added) != 0 {
			t.Errorf("%s alone: gone %v, changed %v, added %v", r, gone, changed, added)
		}
	}
	if len(both) == 0 {
		t.Error("no elements")
	}
}

// A burst the router reports as DELETE, UPDATE, DELETE is applied as one batch
// and reports what it ends as, never the states in between.
func TestABurstIsOneBatch(t *testing.T) {
	recs := readCapture(t, "ddte-7-node-xrd/slapi/capture.jsonl")
	p := newPlayer(t, "r05")
	var burst []slapi.Record
	for _, r := range recs {
		if r.Router != "r05" {
			continue
		}
		at := r.Time.Format("15:04:05")
		if r.Kind == slapi.KindData && at >= "04:15:41" && at < "04:15:42" {
			burst = append(burst, r)
			continue
		}
		if len(burst) == 0 {
			p.play(r)
		}
	}
	if len(burst) < 3 {
		t.Fatalf("%d records in the burst, want at least 3", len(burst))
	}
	var msgs = make([]*slapiMsg, 0, len(burst))
	for _, r := range burst {
		msgs = append(msgs, r.Msg)
	}
	before := len(p.d.Elements())
	ch, err := p.d.Apply("r05", burst[len(burst)-1].Time, msgs...)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch) != 4 { // r03's two links to r04 and its two p2p advertisements
		t.Fatalf("%d changes, want 4:\n%v", len(ch), ch)
	}
	for _, c := range ch {
		if c.Op != topologypb.ChangeOp_CHANGE_OP_DELETE {
			t.Errorf("a %v in the net change of DELETE, UPDATE, DELETE", c.Op)
		}
	}
	if got := len(p.d.Elements()); got != before-4 {
		t.Errorf("%d elements, want %d", got, before-4)
	}
}
