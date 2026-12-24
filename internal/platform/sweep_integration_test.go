// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package platform

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/segmentrouting/ddte/internal/identity"
)

// TestBMPPeerLossSweepsTheStore runs the platform against real NATS and
// Postgres and publishes what GoBMP would: a BMP peer's topology, then its
// peer-down. The elements only that peer announced leave the store after the
// hold-down. The timers are short here; the sweep's logic is tested with a
// fake clock in internal/topology/gobmp.
func TestBMPPeerLossSweepsTheStore(t *testing.T) {
	for _, env := range []string{pgEnv, natsEnv} {
		if os.Getenv(env) == "" {
			t.Fatalf("set %s to run the topology integration test", env)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	resetStreams(t, os.Getenv(natsEnv))

	policy := "version: 1\nprincipals:\n" +
		"- {id: ops, tenant: platform, tier: operator_managed, operator: true, token_sha256: " + identity.HashToken(opsToken) + "}\n"
	policyPath := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(policyPath, []byte(policy), 0o600); err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("t_sweep_%d", os.Getpid())
	t.Cleanup(func() { dropSchema(t, schema) })

	p := startTopology(t, schema, policyPath, func(c *Config) {
		c.SourceHoldDown = time.Second
		c.SourceSweepWindow = 2 * time.Second
	})

	nc, err := nats.Connect(os.Getenv(natsEnv))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	pub := func(topic, payload string) {
		t.Helper()
		if _, err := js.Publish(ctx, "gobmp.parsed."+topic, []byte(payload)); err != nil {
			t.Fatal(err)
		}
	}
	const src = `"router_ip":"10.0.0.25","peer_ip":"10.0.0.17"`
	node := func(id string) string {
		return `{"action":"add",` + src + `,"domain_id":0,"igp_router_id":"` + id + `","protocol_id":2}`
	}
	waitFor := func(what string, wantNodes, wantLinks int) {
		t.Helper()
		eventually(t, what, func() (bool, string) {
			_, els, err := snapshot(as(opsToken), p.conn)
			if err != nil {
				return false, err.Error()
			}
			n, _, l0, l2 := counts(els)
			return n == wantNodes && l0+l2 == wantLinks, fmt.Sprintf("have %d nodes and %d links", n, l0+l2)
		})
	}

	pub("peer", `{"action":"add","router_ip":"10.0.0.25","local_ip":"10.0.0.25","remote_ip":"10.0.0.17","local_asn":100,"remote_asn":100,"local_bgp_id":"10.0.0.25","remote_bgp_id":"10.0.0.17"}`)
	pub("ls_node", node("0000.0000.0001"))
	pub("ls_node", node("0000.0000.0002"))
	pub("ls_link", `{"action":"add",`+src+`,"domain_id":0,"protocol_id":2,"igp_router_id":"0000.0000.0001","remote_igp_router_id":"0000.0000.0002","local_link_id":1,"remote_link_id":1,"igp_metric":10}`)
	waitFor("the peer's topology to reach the store", 2, 1)

	// The BGP session to that peer goes down, and the peer never returns.
	pub("peer", `{"action":"down","router_ip":"10.0.0.25","remote_ip":"10.0.0.17","remote_asn":100,"remote_bgp_id":"10.0.0.17","bmp_reason":1}`)
	waitFor("the lost peer's elements to leave the store", 0, 0)
}
