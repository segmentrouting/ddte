// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package gobmp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/segmentrouting/ddte/internal/topology"
)

// A BMP router and two BGP peers that send it BGP-LS.
const (
	routerIP = "10.0.0.25"
	peerA    = "10.0.0.17"
	peerB    = "10.0.0.31"
)

var epoch = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

// via stamps a message as learned from a BGP peer through the BMP router.
func via(peer string, m topology.Message) topology.Message {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(m.Payload, &fields); err != nil {
		panic(err)
	}
	fields["router_ip"] = json.RawMessage(`"` + routerIP + `"`)
	fields["peer_ip"] = json.RawMessage(`"` + peer + `"`)
	b, err := json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	return topology.Message{Topic: m.Topic, Payload: b}
}

func withdraw(m topology.Message) topology.Message {
	return topology.Message{Topic: m.Topic, Payload: []byte(strings.Replace(string(m.Payload), `"action":"add"`, `"action":"del"`, 1))}
}

// peerUp and peerDown are the peer messages GoBMP publishes when a BGP session
// of the BMP router comes up or goes down. A down message names only the peer.
func peerUp(peer string) topology.Message {
	return msg("peer", `{"action":"add","router_ip":"`+routerIP+`","local_ip":"`+routerIP+`","remote_ip":"`+peer+
		`","local_asn":100,"remote_asn":100,"local_bgp_id":"`+routerIP+`","remote_bgp_id":"`+peer+`"}`)
}

func peerDown(peer string) topology.Message {
	return msg("peer", `{"action":"down","router_ip":"`+routerIP+`","remote_ip":"`+peer+`","remote_asn":100,"remote_bgp_id":"`+peer+`","bmp_reason":1}`)
}

func newTracked(c *clock) *Normalizer {
	return New(nil, WithClock(c.now), WithSourceTimers(30*time.Second, 5*time.Minute))
}

func hasLink(n *Normalizer) bool { return findLink(n) != nil }

func TestRecordStaysWhileAnotherPeerHoldsIt(t *testing.T) {
	c := &clock{epoch}
	n := newTracked(c)
	for _, id := range []string{"0000.0000.0001", "0000.0000.0002"} {
		apply1(t, n, via(peerA, node(id, 2, "")))
		apply1(t, n, via(peerB, node(id, 2, "")))
	}
	l := link("0000.0000.0001", "0000.0000.0002", 1, "")
	apply1(t, n, via(peerA, l))
	apply1(t, n, via(peerB, l))

	// peer A withdraws the link, peer B still advertises it.
	if ch := apply1(t, n, via(peerA, withdraw(l))); len(ch) != 0 || !hasLink(n) {
		t.Fatalf("a withdrawal by one peer removed what another holds: %q", ops(ch))
	}
	ch := apply1(t, n, via(peerB, withdraw(l)))
	if ops(ch) != "DEL:link" || hasLink(n) {
		t.Fatalf("the last withdrawal changes = %q", ops(ch))
	}
}

func TestPeerDownKeepsItsRecordsForTheHoldDownThenRemovesThem(t *testing.T) {
	c := &clock{epoch}
	n := newTracked(c)
	apply1(t, n, peerUp(peerA))
	apply1(t, n, via(peerA, node("0000.0000.0001", 2, "")))
	apply1(t, n, via(peerA, node("0000.0000.0002", 2, "")))
	apply1(t, n, via(peerA, link("0000.0000.0001", "0000.0000.0002", 1, "")))
	apply1(t, n, via(peerB, node("0000.0000.0001", 2, ""))) // peer B holds node 1 too

	apply1(t, n, peerDown(peerA))
	c.advance(29 * time.Second)
	if ch := n.Expire(c.now()); len(ch) != 0 || !hasLink(n) {
		t.Fatalf("elements went inside the hold-down: %q", ops(ch))
	}
	c.advance(time.Second)
	ch := n.Expire(c.now())
	if findNode(n, "0000.0000.0002") != nil || hasLink(n) {
		t.Fatalf("after the hold-down node 2 and the link should be gone; changes %q", ops(ch))
	}
	if findNode(n, "0000.0000.0001") == nil {
		t.Fatal("node 1 is still advertised by peer B and must stay")
	}
}

func TestPeerThatComesBackAndDoesNotResendAnElementLosesIt(t *testing.T) {
	c := &clock{epoch}
	n := newTracked(c)
	apply1(t, n, peerUp(peerA))
	apply1(t, n, via(peerA, node("0000.0000.0001", 2, "")))
	apply1(t, n, via(peerA, node("0000.0000.0002", 2, "")))
	apply1(t, n, via(peerA, node("0000.0000.0003", 2, "")))
	apply1(t, n, via(peerA, link("0000.0000.0001", "0000.0000.0002", 1, "")))

	apply1(t, n, peerDown(peerA))
	c.advance(10 * time.Second)
	apply1(t, n, peerUp(peerA))
	// It sends nodes 1 and 2 and the link again, not node 3.
	apply1(t, n, via(peerA, node("0000.0000.0001", 2, "")))
	apply1(t, n, via(peerA, node("0000.0000.0002", 2, "")))
	apply1(t, n, via(peerA, link("0000.0000.0001", "0000.0000.0002", 1, "")))

	c.advance(4 * time.Minute)
	if ch := n.Expire(c.now()); len(ch) != 0 {
		t.Fatalf("elements went before the sweep window ended: %q", ops(ch))
	}
	c.advance(time.Minute)
	ch := n.Expire(c.now())
	if ops(ch) != "DEL:node" || findNode(n, "0000.0000.0003") != nil {
		t.Fatalf("sweep changes = %q, want only node 3 removed", ops(ch))
	}
	if !hasLink(n) || findNode(n, "0000.0000.0001") == nil {
		t.Fatal("what the peer sent again must stay")
	}
}

func TestBMPSessionRestartSweepsWithoutAPeerDown(t *testing.T) {
	// The router's BMP session to GoBMP restarts: every peer comes up again,
	// with no down before it.
	c := &clock{epoch}
	n := newTracked(c)
	apply1(t, n, peerUp(peerA))
	apply1(t, n, via(peerA, node("0000.0000.0001", 2, "")))
	apply1(t, n, via(peerA, node("0000.0000.0002", 2, "")))

	apply1(t, n, peerUp(peerA))
	apply1(t, n, via(peerA, node("0000.0000.0001", 2, "")))
	c.advance(5 * time.Minute)
	n.Expire(c.now())
	if findNode(n, "0000.0000.0002") != nil || findNode(n, "0000.0000.0001") == nil {
		t.Fatal("only the node that was not sent again should be removed")
	}
}

func TestPeerDownRemovesTheBGPSession(t *testing.T) {
	c := &clock{epoch}
	n := newTracked(c)
	apply1(t, n, node("0000.0000.0001", 2, `,"router_id":"10.0.0.1","asn":100`))
	eBGP := msg("peer", `{"action":"add","router_ip":"`+routerIP+`","local_asn":100,"remote_asn":200,"local_ip":"`+routerIP+`","remote_ip":"10.1.1.2","local_bgp_id":"10.0.0.1","remote_bgp_id":"10.2.2.2"}`)
	apply1(t, n, eBGP)
	ch := apply1(t, n, msg("peer", `{"action":"down","router_ip":"`+routerIP+`","remote_ip":"10.1.1.2","remote_asn":200,"remote_bgp_id":"10.2.2.2"}`))
	if !strings.Contains(ops(ch), "DEL:peering") || !strings.Contains(ops(ch), "DEL:bgpnode") {
		t.Fatalf("a down message changes = %q, want the session's elements withdrawn", ops(ch))
	}
}

func TestMessagesWithoutASourceBehaveAsBefore(t *testing.T) {
	c := &clock{epoch}
	n := newTracked(c)
	apply1(t, n, node("0000.0000.0001", 2, ""))
	apply1(t, n, node("0000.0000.0002", 2, ""))
	l := link("0000.0000.0001", "0000.0000.0002", 1, "")
	apply1(t, n, l)
	c.advance(24 * time.Hour)
	if ch := n.Expire(c.now()); len(ch) != 0 || !hasLink(n) {
		t.Fatalf("records with no source must never expire: %q", ops(ch))
	}
	if ch := apply1(t, n, withdraw(l)); ops(ch) != "DEL:link" {
		t.Fatalf("a withdrawal with no source changes = %q", ops(ch))
	}
}

func TestReplayedMessagesLeaveTheSameState(t *testing.T) {
	// Applying a stream twice, as a restart does, ends in the same state and
	// leaves nothing to sweep.
	c := &clock{epoch}
	n := newTracked(c)
	stream := []topology.Message{
		peerUp(peerA),
		via(peerA, node("0000.0000.0001", 2, "")),
		via(peerA, node("0000.0000.0002", 2, "")),
		via(peerA, link("0000.0000.0001", "0000.0000.0002", 1, "")),
	}
	for _, m := range stream {
		apply1(t, n, m)
	}
	want := len(n.Elements())
	for _, m := range stream[1:] { // the records again, with no new peer-up
		apply1(t, n, m)
	}
	c.advance(time.Hour)
	if ch := n.Expire(c.now()); len(ch) != 0 || len(n.Elements()) != want {
		t.Fatalf("a replay changed the state: %q, %d elements want %d", ops(ch), len(n.Elements()), want)
	}
}
