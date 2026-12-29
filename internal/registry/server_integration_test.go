// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package registry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/store"
)

const dsnEnv = "DDTE_TEST_POSTGRES_DSN"

func dsn(t *testing.T) string {
	t.Helper()
	d := os.Getenv(dsnEnv)
	if d == "" {
		t.Fatalf("set %s to run the registry integration tests", dsnEnv)
	}
	return d
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func schemaName(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("regsrv_%d", os.Getpid())
	t.Cleanup(func() {
		conn, err := pgx.Connect(context.Background(), dsn(t))
		if err != nil {
			return
		}
		defer func() { _ = conn.Close(context.Background()) }() // nothing to lose on close
		_, _ = conn.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+name+" CASCADE")
	})
	return name
}

// The registry starts, migrates its own database, answers the health check as
// SERVING, and stops cleanly when its context ends, with no platform process.
func TestRegistryServesHealthAndStops(t *testing.T) {
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Dev: true, PostgresDSN: dsn(t), PostgresSchema: schemaName(t)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, lis, cfg, quiet()) }()

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }() // nothing to lose on close
	cctx, ccancel := context.WithTimeout(ctx, 30*time.Second)
	defer ccancel()
	resp, err := healthpb.NewHealthClient(conn).Check(cctx, &healthpb.HealthCheckRequest{}, grpc.WaitForReady(true))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("status = %v, want SERVING", resp.Status)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("Serve = %v, want nil or context.Canceled", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Serve did not stop")
	}
}

// With the database gone the registry says NOT_SERVING instead of SERVING, so
// an orchestrator stops sending it work.
func TestHealthIsNotServingWithoutDatabase(t *testing.T) {
	st, err := store.Open(context.Background(), store.Options{DSN: dsn(t), Schema: schemaName(t)})
	if err != nil {
		t.Fatal(err)
	}
	h := health{st}
	resp, err := h.Check(context.Background(), &healthpb.HealthCheckRequest{})
	if err != nil || resp.Status != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("with a database: %v, %v", resp, err)
	}
	st.Close()
	resp, err = h.Check(context.Background(), &healthpb.HealthCheckRequest{})
	if err != nil || resp.Status != healthpb.HealthCheckResponse_NOT_SERVING {
		t.Fatalf("without a database: %v, %v", resp, err)
	}
}

// Open WatchAvailable and WatchPreemptions streams do not hold up shutdown: the
// registry ends them cleanly, so a client sees the end of stream, not an error.
func TestShutdownEndsOpenStreamsCleanly(t *testing.T) {
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Dev: true, PostgresDSN: dsn(t), PostgresSchema: schemaName(t)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, lis, cfg, quiet()) }()

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }() // nothing to lose on close
	cctx, ccancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer ccancel()
	bw := registrypb.NewBandwidthServiceClient(conn)
	avail, err := bw.WatchAvailable(cctx, &registrypb.WatchAvailableRequest{}, grpc.WaitForReady(true))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := avail.Recv()
	if err != nil || !snap.GetSnapshot() {
		t.Fatalf("first message = %v, %v; want a snapshot", snap, err)
	}
	pre, err := bw.WatchPreemptions(cctx, &registrypb.WatchPreemptionsRequest{}, grpc.WaitForReady(true))
	if err != nil {
		t.Fatal(err)
	}
	// WatchPreemptions sends nothing until an event happens, so the test cannot
	// tell when the server has subscribed it. One that shutdown overtakes is
	// told Unavailable, which a client treats as "reconnect elsewhere".

	cancel()
	for name, recv := range map[string]func() error{
		"WatchAvailable":   func() error { _, err := avail.Recv(); return err },
		"WatchPreemptions": func() error { _, err := pre.Recv(); return err },
	} {
		err := recv()
		if errors.Is(err, io.EOF) || (name == "WatchPreemptions" && status.Code(err) == codes.Unavailable) {
			continue
		}
		t.Errorf("%s ended with %v, want io.EOF", name, err)
	}
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("Serve = %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Serve did not stop with streams open")
	}
}

// The registry serves the group registry and the operator view over gRPC.
func TestRegistryServesGroups(t *testing.T) {
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Dev: true, PostgresDSN: dsn(t), PostgresSchema: schemaName(t)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, lis, cfg, quiet()) }()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("Serve = %v", err)
		}
	}()
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }() // nothing to lose on close
	cctx, ccancel := context.WithTimeout(ctx, 30*time.Second)
	defer ccancel()

	key := &registrypb.AssociationKey{Tenant: "acme", Type: commonpb.AssociationType_ASSOCIATION_TYPE_DISJOINT, Id: "g1"}
	gc := registrypb.NewGroupServiceClient(conn)
	d, err := gc.Designate(cctx, &registrypb.DesignateRequest{Key: key, AgentAddress: "a.example.net:9000"}, grpc.WaitForReady(true))
	if err != nil || !d.GetDesignatedByCaller() || d.GetRenewInterval().AsDuration() != 10*time.Second {
		t.Fatalf("Designate = %v, %v; want the caller designated and a 10s renew interval", d, err)
	}
	if r, err := gc.Renew(cctx, &registrypb.RenewRequest{Key: key, AgentAddress: "a.example.net:9000"}); err != nil || !r.GetHeld() {
		t.Fatalf("Renew = %v, %v", r, err)
	}
	if g, err := gc.GetDesignation(cctx, &registrypb.GetDesignationRequest{Key: key}); err != nil || g.GetDesignatedAgentAddress() != "a.example.net:9000" {
		t.Fatalf("GetDesignation = %v, %v", g, err)
	}
	l, err := registrypb.NewRegistryViewServiceClient(conn).ListAssociationGroups(cctx, &registrypb.ListAssociationGroupsRequest{})
	if err != nil || len(l.GetGroups()) != 1 {
		t.Fatalf("ListAssociationGroups = %v, %v", l, err)
	}
}

// The registry serves templates and colors over gRPC, with no platform.
func TestRegistryServesTemplatesAndColors(t *testing.T) {
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Dev: true, PostgresDSN: dsn(t), PostgresSchema: schemaName(t)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, lis, cfg, quiet()) }()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("Serve = %v", err)
		}
	}()
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }() // nothing to lose on close
	// Not derived from the server's context, so the client sees the server end the stream.
	cctx, ccancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer ccancel()

	c := registrypb.NewIntentTemplateServiceClient(conn)
	w, err := c.WatchTemplates(cctx, &registrypb.WatchTemplatesRequest{}, grpc.WaitForReady(true))
	if err != nil {
		t.Fatal(err)
	}
	if m, err := w.Recv(); err != nil || len(m.GetIntentTemplates()) != 0 {
		t.Fatalf("first message = %v, %v; want the empty set", m, err)
	}
	if _, err := c.CreateIntentTemplate(cctx, &registrypb.CreateIntentTemplateRequest{
		IntentTemplate: &registrypb.IntentTemplate{Name: "low-delay", Cost: "link.delay_us"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetColor(cctx, &registrypb.SetColorRequest{Entry: &registrypb.ColorEntry{Color: 100, TemplateName: "low-delay"}}); err != nil {
		t.Fatal(err)
	}
	for {
		m, err := w.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if len(m.GetColors()) == 1 && len(m.GetIntentTemplates()) == 1 {
			break
		}
	}
	// Shutdown ends the stream with a clean end of stream.
	cancel()
	if _, err := w.Recv(); !errors.Is(err, io.EOF) {
		t.Errorf("the stream ended with %v, want io.EOF", err)
	}
}
