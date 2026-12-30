// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sldecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/slapi"
	"github.com/segmentrouting/ddte/internal/topology"
	sl "github.com/segmentrouting/ddte/third_party/cisco-service-layer/gen/go"
)

func readCapture(t testing.TB, path string) []slapi.Record {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "..", "lab", "datasets", path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	recs, err := slapi.ReadCapture(f)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// player replays capture records into a Decoder, in file order, as the agent's
// feed will: a session's start, its messages, its end, and its loss.
type player struct {
	t   testing.TB
	d   *Decoder
	now time.Time
}

func newPlayer(t testing.TB, routers ...string) *player {
	t.Helper()
	p := &player{t: t, now: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)}
	var rcs []RouterConfig
	for _, r := range routers {
		rcs = append(rcs, RouterConfig{Name: r})
	}
	d, err := New(Config{Routers: rcs, Now: func() time.Time { return p.now }})
	if err != nil {
		t.Fatal(err)
	}
	p.d = d
	return p
}

// play applies one record, and returns the changes it made.
func (p *player) play(r slapi.Record) []topology.Change {
	p.t.Helper()
	p.now = r.Time
	switch r.Kind {
	case slapi.KindStart:
		if err := p.d.Start(r.Router); err != nil {
			p.t.Fatal(err)
		}
	case slapi.KindData, slapi.KindEnd:
		ch, err := p.d.Apply(r.Router, r.Time, r.Msg)
		if err != nil {
			p.t.Fatal(err)
		}
		return ch
	case slapi.KindDisconnect:
		if err := p.d.Lost(r.Router); err != nil {
			p.t.Fatal(err)
		}
	}
	return nil
}

// counts of the elements by kind.
type tally struct{ nodes, links, prefixes, adverts, sids, peerings, bgpNodes int }

func count(els []*topologypb.Element) tally {
	var t tally
	for _, e := range els {
		switch k := e.GetKind().(type) {
		case *topologypb.Element_Node:
			t.nodes++
			t.sids += len(k.Node.NodeSids)
		case *topologypb.Element_Link:
			t.links++
		case *topologypb.Element_Prefix:
			t.prefixes++
		case *topologypb.Element_PrefixAdvertisement:
			t.adverts++
		case *topologypb.Element_BgpPeeringLink:
			t.peerings++
		case *topologypb.Element_BgpNode:
			t.bgpNodes++
		}
	}
	return t
}

func normalizeJSON(t testing.TB, raw []byte) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// slapiMsg is a Service Layer message, for the tests that build their own.
type slapiMsg = sl.SLBgplsTopoNotifMsg
