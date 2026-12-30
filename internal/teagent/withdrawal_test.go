// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"path/filepath"
	"strings"
	"testing"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/dataset"
	"github.com/segmentrouting/ddte/internal/datasettest"
	"github.com/segmentrouting/ddte/internal/topology"
	"github.com/segmentrouting/ddte/internal/topology/gobmp"
)

// feedLinks plays link messages through the normalizer, as the platform's
// ingestor would, and applies what comes out to the agent's graph.
func (e *env) feedLinks(n *gobmp.Normalizer, msgs []topology.Message) {
	e.t.Helper()
	seq := e.net.Graph.Sequence()
	var changes []*topologypb.TopologyChange
	for _, m := range msgs {
		out, err := n.Apply(m)
		if err != nil {
			e.t.Fatal(err)
		}
		for _, c := range out {
			seq++
			changes = append(changes, &topologypb.TopologyChange{Sequence: seq, Op: c.Op, Element: c.Element})
		}
	}
	d, err := e.net.Graph.ApplyDelta(changes...)
	if err != nil {
		e.t.Fatal(err)
	}
	e.svc.Changed(d)
}

func outerDestination(t *testing.T, r *commonpb.PathResult) string {
	t.Helper()
	if len(r.GetPrimary()) != 1 {
		t.Fatalf("%d instructions, want 1: %v", len(r.GetPrimary()), r)
	}
	return r.GetPrimary()[0].GetSrv6().GetOuterDestination()
}

// TestAWithdrawnLinkMovesThePathAndItsReturnMovesItBack replays a link-down
// and a link-up of r03-r04 on the 7-node dataset, the withdrawal in the shape
// GoBMP sends (no link IDs), and checks that the agent pushes the new path each
// time. low-delay r01 to r07 goes through r03 (fc00:0:3:7::) while the link is
// there and straight to r07 (fc00:0:7::) while it is not.
func TestAWithdrawnLinkMovesThePathAndItsReturnMovesItBack(t *testing.T) {
	const set = "ddte-7-node"
	e := newEnv(t, setup{dataset: set})

	var all, between []topology.Message
	for _, tp := range dataset.Topics() {
		err := dataset.EachMessage(filepath.Join(datasettest.Dir(set), "gobmp", dataset.FileName(tp.Name)), func(b []byte) error {
			m := topology.Message{Topic: tp.Name, Payload: append([]byte(nil), b...)}
			all = append(all, m)
			s := string(b)
			if tp.Name == "ls_link" && strings.Contains(s, `"igp_router_id":"0000.0000.0003"`) && strings.Contains(s, `"remote_igp_router_id":"0000.0000.0004"`) ||
				tp.Name == "ls_link" && strings.Contains(s, `"igp_router_id":"0000.0000.0004"`) && strings.Contains(s, `"remote_igp_router_id":"0000.0000.0003"`) {
				between = append(between, m)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(between) != 4 {
		t.Fatalf("%d r03-r04 messages, want 4 (two ends, two MTs)", len(between))
	}
	n := gobmp.New(nil)
	if _, err := n.ApplyBatch(all); err != nil {
		t.Fatal(err)
	}

	var withdrawals []topology.Message
	for _, m := range between {
		w, err := dataset.Withdrawal("ls_link", m.Payload)
		if err != nil {
			t.Fatal(err)
		}
		withdrawals = append(withdrawals, topology.Message{Topic: "ls_link", Payload: w})
	}

	cl := e.open(t, hostToken, &endpointpb.Hello{Capabilities: bothModes, SourceAddresses: []string{"fc00:0:101:1::2"}})
	res := cl.ask(t, pathReq("low-delay", toAddress("fc00:0:107:1::2"), "d02-low-delay")).GetResult()
	if res == nil {
		t.Fatal("no path before the withdrawal")
	}
	if got := outerDestination(t, res); got != "fc00:0:3:7::" {
		t.Fatalf("before the withdrawal: %s, want fc00:0:3:7::", got)
	}

	e.feedLinks(n, withdrawals)
	u := cl.nextPushed(t)
	if u == nil || u.GetKind() != endpointpb.UpdateKind_UPDATE_KIND_REPLACE {
		t.Fatalf("after the withdrawal: update %v, want a replacement", u)
	}
	if got := outerDestination(t, u.GetReplacement()); got != "fc00:0:7::" {
		t.Fatalf("after the withdrawal: %s, want fc00:0:7::", got)
	}

	// The endpoint adopts the replacement, then the link comes back.
	if r := cl.renew(t, u.GetReplacement().GetLease().GetLeaseId()); len(r.GetRenewed()) != 1 {
		t.Fatalf("the replacement could not be renewed: %v", r)
	}
	e.feedLinks(n, between)
	u = cl.nextPushed(t)
	if u == nil || u.GetKind() != endpointpb.UpdateKind_UPDATE_KIND_REPLACE {
		t.Fatalf("after the link returned: update %v, want a replacement", u)
	}
	if got := outerDestination(t, u.GetReplacement()); got != "fc00:0:3:7::" {
		t.Fatalf("after the link returned: %s, want fc00:0:3:7::", got)
	}
}
