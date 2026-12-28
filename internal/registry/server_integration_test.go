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
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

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
