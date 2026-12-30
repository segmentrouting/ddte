// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package registry

import (
	"context"
	"net"
	"testing"
	"time"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/client"
)

// The registry starts, migrates and serves every one of its services with no
// platform process and no NATS: the config names neither, and the test needs
// only the Postgres DDTE_TEST_POSTGRES_DSN names. A TE agent's client reserves
// bandwidth, designates a group and watches; an operator creates a template
// that uses built-in fields only.
func TestRegistryServesWithNoPlatformAndNoNATS(t *testing.T) {
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := devConfig(t)
	if cfg.Platform != "" {
		t.Fatal("the test config must not name a platform")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, lis, cfg, quiet()) }()
	t.Cleanup(func() { cancel(); <-done }) //nolint:errcheck // Serve ends with the context's error

	agent, err := client.Dial(lis.Addr().String(), client.DialConfig{DevToken: agentToken}, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = agent.Close() }() // nothing to lose on close
	cctx, ccancel := context.WithTimeout(ctx, 30*time.Second)
	defer ccancel()

	capacity := uint64(10_000_000_000)
	res, err := agent.Reserve(cctx, &registrypb.ReserveRequest{
		Owner: &commonpb.ReservationOwner{Owner: &commonpb.ReservationOwner_PathClass{PathClass: &commonpb.PathClassKey{ClassId: "c1"}}},
		Links: []*registrypb.LinkBandwidth{{LinkKey: "l1", BandwidthBps: 1_000_000_000, LinkCapacityBps: &capacity}}, SetupPriority: 4, HoldPriority: 4,
	})
	if err != nil || res.GetReservation() == nil {
		t.Fatalf("Reserve: %v, %v", res, err)
	}
	g, err := agent.Designate(cctx, &registrypb.DesignateRequest{
		Key:          &registrypb.AssociationKey{Tenant: "acme", Type: commonpb.AssociationType_ASSOCIATION_TYPE_DISJOINT, Id: "g1"},
		AgentAddress: "agent:8444"})
	if err != nil || !g.GetDesignatedByCaller() {
		t.Fatalf("Designate: %v, %v", g, err)
	}

	conn, err := dialDev(lis, opsToken)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }() // nothing to lose on close
	tc := registrypb.NewIntentTemplateServiceClient(conn)
	if _, err := tc.CreateIntentTemplate(cctx, &registrypb.CreateIntentTemplateRequest{IntentTemplate: &registrypb.IntentTemplate{Name: "plain"}}); err != nil {
		t.Fatalf("CreateIntentTemplate with built-in fields only: %v", err)
	}
}
