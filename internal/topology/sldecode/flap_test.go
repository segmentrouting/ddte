// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sldecode

import "testing"

// TestTheLinkFlapOfTheTwentyTwoNodeCapture replays the capture of flapping the
// link between xrd02 and xrd03: the two directions go down 12 s apart, one
// direction's entries are deleted, updated and deleted again within a second,
// and the link returns. The topology is checked after the record that ends each
// step (indexes are record positions in the file).
func TestTheLinkFlapOfTheTwentyTwoNodeCapture(t *testing.T) {
	recs := readCapture(t, "srv6-labs-22/slapi/capture.jsonl")
	p := newPlayer(t, "xrd25")
	full := tally{nodes: 17, links: 108, prefixes: 143, adverts: 273, sids: 53, peerings: 4, bgpNodes: 2}
	steps := []struct {
		after int
		what  string
		want  tally
	}{
		{467, "after the dump", full},
		{475, "one direction down: both its links (IPv4, IPv6) and the two p2p adverts gone", tally{17, 106, 143, 271, 53, 4, 2}},
		{477, "the router re-advertises the prefixes", tally{17, 106, 143, 273, 53, 4, 2}},
		{479, "the other direction's links deleted", tally{17, 104, 143, 273, 53, 4, 2}},
		{480, "DELETE, UPDATE, DELETE: one link back", tally{17, 105, 143, 273, 53, 4, 2}},
		{483, "and deleted again", tally{17, 104, 143, 273, 53, 4, 2}},
		{len(recs) - 1, "the link is back", full},
	}
	i := 0
	for _, s := range steps {
		for ; i <= s.after; i++ {
			p.play(recs[i])
		}
		if got := count(p.d.Elements()); got != s.want {
			t.Errorf("record %d, %s: %+v, want %+v", s.after, s.what, got, s.want)
		}
	}
	if c := p.d.Counts(); len(c) != 0 {
		t.Errorf("entries left out: %v", c)
	}
}
