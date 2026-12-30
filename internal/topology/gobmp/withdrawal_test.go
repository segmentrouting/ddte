// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package gobmp

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/dataset"
	"github.com/segmentrouting/ddte/internal/topology"
)

const (
	r03 = "0000.0000.0003"
	r04 = "0000.0000.0004"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "live-withdrawal", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fromTheOtherEnd returns an add as the router at the far end of the same
// adjacency advertises it: the nodes, link IDs and addresses swapped.
func fromTheOtherEnd(t *testing.T, add []byte) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(add, &m); err != nil {
		t.Fatal(err)
	}
	for _, p := range [][2]string{
		{"igp_router_id", "remote_igp_router_id"}, {"local_link_id", "remote_link_id"},
		{"local_link_ip", "remote_link_ip"}, {"local_link_ipv6", "remote_link_ipv6"},
	} {
		m[p[0]], m[p[1]] = m[p[1]], m[p[0]]
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func links(n *Normalizer) []*topologypb.Link {
	var out []*topologypb.Link
	for _, e := range n.Elements() {
		if l := e.GetLink(); l != nil {
			out = append(out, l)
		}
	}
	return out
}

func TestLiveWithdrawalCarriesNoLinkIDs(t *testing.T) {
	// The del is what GoBMP sent; this is the fact the fix rests on.
	var del lsLink
	if err := json.Unmarshal(fixture(t, "del_r03_r04_mt2.json"), &del); err != nil {
		t.Fatal(err)
	}
	if !del.deleted() || del.LocalLinkID != nil || del.RemoteLinkID != nil || del.LocalIP == "" {
		t.Fatalf("fixture is not a withdrawal without link IDs: %+v", del)
	}
}

func TestLiveWithdrawalRemovesTheLink(t *testing.T) {
	n := New(nil)
	apply1(t, n, node(r03, 2, ""))
	apply1(t, n, node(r04, 2, ""))
	// The captured add is r04's end; r03's end is the same message from the
	// other side, which is the link the captured del names.
	apply1(t, n, msg("ls_link", string(fixture(t, "add_r04_r03_mt2.json"))))
	apply1(t, n, msg("ls_link", string(fromTheOtherEnd(t, fixture(t, "add_r04_r03_mt2.json")))))
	if got := links(n); len(got) != 2 {
		t.Fatalf("%d links after the adds, want 2", len(got))
	}
	ch := apply1(t, n, msg("ls_link", string(fixture(t, "del_r03_r04_mt2.json"))))
	if ops(ch) != "DEL:link" {
		t.Fatalf("changes = %q, want one link delete", ops(ch))
	}
	got := links(n)
	if len(got) != 1 || got[0].LocalNodeKey != topology.NodeKey(0, r04) {
		t.Fatalf("links left = %v, want only the r04 end", got)
	}
	if c := n.Counts(); len(c) != 0 {
		t.Errorf("counts = %v, want none", c)
	}
}

// TestWithdrawalOfEveryLinkAsGoBMPSendsIt withdraws and restores each end of
// the r03-r04 link in both MTs of the 7-node dataset, as the replay collector
// would play a link-down.
func TestWithdrawalOfEveryLinkAsGoBMPSendsIt(t *testing.T) {
	n := New(nil)
	feed(t, n, load(t, "ddte-7-node"))
	before := len(links(n))
	var adds []topology.Message
	for _, m := range load(t, "ddte-7-node") {
		if m.Topic != "ls_link" {
			continue
		}
		var r lsLink
		if err := json.Unmarshal(m.Payload, &r); err != nil {
			t.Fatal(err)
		}
		if r.IGPRouterID+r.RemoteIGPRouterID == r03+r04 || r.IGPRouterID+r.RemoteIGPRouterID == r04+r03 {
			adds = append(adds, m)
		}
	}
	if len(adds) != 4 { // two ends, MT 0 and MT 2
		t.Fatalf("%d r03-r04 records in the dataset, want 4", len(adds))
	}
	for i, m := range adds {
		del, err := dataset.Withdrawal("ls_link", m.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(del), "local_link_id") {
			t.Fatal("the withdrawal still has link IDs")
		}
		apply1(t, n, msg("ls_link", string(del)))
		if got, want := len(links(n)), before-i-1; got != want {
			t.Fatalf("after withdrawing %d, %d links, want %d", i+1, got, want)
		}
	}
	if len(n.addrLinks) != len(links(n)) || len(n.linkAddrs) != len(links(n)) {
		t.Errorf("address index holds %d and %d entries for %d links", len(n.addrLinks), len(n.linkAddrs), len(links(n)))
	}
	for _, m := range adds {
		apply1(t, n, m)
	}
	if got := len(links(n)); got != before {
		t.Fatalf("after restoring, %d links, want %d", got, before)
	}
	if c := n.Counts(); len(c) != 0 {
		t.Errorf("counts = %v, want none", c)
	}
}

func TestWithdrawalThatMatchesNothingOrSeveralIsLeftAlone(t *testing.T) {
	setup := func() *Normalizer {
		n := New(slog.New(slog.DiscardHandler))
		apply1(t, n, node(r03, 2, ""))
		apply1(t, n, node(r04, 2, ""))
		return n
	}
	add := func(n *Normalizer, id, remote int) {
		apply1(t, n, msg("ls_link", `{"action":"add","domain_id":0,"protocol_id":2,"igp_router_id":"`+r03+`","remote_igp_router_id":"`+r04+
			`","local_link_id":`+itoa(id)+`,"remote_link_id":`+itoa(remote)+`,"local_link_ip":"2001:db8::1","remote_link_ip":"2001:db8::2","igp_metric":1}`))
	}
	del := func(n *Normalizer, local string) {
		apply1(t, n, msg("ls_link", `{"action":"del","domain_id":0,"protocol_id":2,"igp_router_id":"`+r03+`","remote_igp_router_id":"`+r04+
			`","local_link_ip":"`+local+`","remote_link_ip":"2001:db8::2"}`))
	}
	t.Run("nothing", func(t *testing.T) {
		n := setup()
		add(n, 1, 2)
		del(n, "2001:db8::99")
		if len(links(n)) != 1 || n.Counts()["ls_link/delete_matches_nothing"] != 1 {
			t.Fatalf("links %d, counts %v", len(links(n)), n.Counts())
		}
	})
	t.Run("several", func(t *testing.T) {
		n := setup()
		add(n, 1, 2)
		add(n, 3, 4) // same addresses, other IDs: the del cannot say which
		del(n, "2001:db8::1")
		if len(links(n)) != 2 || n.Counts()["ls_link/delete_matches_several"] != 1 {
			t.Fatalf("links %d, counts %v", len(links(n)), n.Counts())
		}
	})
}

func TestAWithdrawalWithLinkIDsStillMatchesExactly(t *testing.T) {
	n := New(nil)
	apply1(t, n, node(r03, 2, ""))
	apply1(t, n, node(r04, 2, ""))
	apply1(t, n, link(r03, r04, 7, ""))
	apply1(t, n, msg("ls_link", `{"action":"del","domain_id":0,"protocol_id":2,"igp_router_id":"`+r03+`","remote_igp_router_id":"`+r04+`","local_link_id":7,"remote_link_id":1}`))
	if len(links(n)) != 0 || len(n.Counts()) != 0 {
		t.Fatalf("links %d, counts %v", len(links(n)), n.Counts())
	}
}

func TestSIDWithdrawalWithoutAnMTMatchesTheStoredSID(t *testing.T) {
	const id, sid = "0000.0000.0015", "fc00:0:15::"
	add := `{"action":"add","domain_id":0,"igp_router_id":"` + id + `","protocol_id":2,"srv6_sid":"` + sid + `","mt_id_tlv":{"mt_id":2},"srv6_endpoint_behavior":{"algo":0,"endpoint_behavior":48}}`
	del := `{"action":"del","domain_id":0,"igp_router_id":"` + id + `","protocol_id":2,"srv6_sid":"` + sid + `"}`
	n := New(nil)
	apply1(t, n, node(id, 2, ""))
	apply1(t, n, msg("ls_srv6_sid", add))
	if got := findNode(n, id).NodeSids; len(got) != 1 {
		t.Fatalf("node SIDs = %v", got)
	}
	apply1(t, n, msg("ls_srv6_sid", del))
	if got := findNode(n, id).NodeSids; len(got) != 0 {
		t.Fatalf("node SIDs = %v, want none", got)
	}
	// An unmatched one is counted.
	apply1(t, n, msg("ls_srv6_sid", del))
	if n.Counts()["ls_srv6_sid/delete_matches_nothing"] != 1 {
		t.Errorf("counts = %v", n.Counts())
	}
}

func TestMessagesLeftOutAreCounted(t *testing.T) {
	n := New(nil)
	apply1(t, n, msg("unicast_prefix_v6", `{"action":"add"}`))
	apply1(t, n, msg("ls_link", `{"action":"add","protocol_id":4,"igp_router_id":"a","remote_igp_router_id":"b"}`))
	apply1(t, n, msg("ls_node", `{"action":"add","protocol_id":7,"igp_router_id":"a"}`))
	if _, err := n.Apply(msg("ls_link", `{"action":"add","protocol_id":2}`)); err == nil {
		t.Fatal("a link without router IDs was accepted")
	}
	want := map[string]uint64{
		"unicast_prefix_v6/unhandled_topic": 1, "ls_link/not_igp": 1, "ls_node/bgp_node": 1, "ls_link/rejected": 1,
	}
	got := n.Counts()
	if len(got) != len(want) {
		t.Fatalf("counts = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("counts[%s] = %d, want %d", k, got[k], v)
		}
	}
}
