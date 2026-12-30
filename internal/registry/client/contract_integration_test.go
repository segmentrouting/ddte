// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package client_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/segmentrouting/ddte/internal/policy"
	"github.com/segmentrouting/ddte/internal/registry"
	"github.com/segmentrouting/ddte/internal/registry/client"
)

const (
	tokenA = "contract-token-a"
	tokenB = "contract-token-b"
)

var schemaSeq atomic.Int64

// TestContractRegistry runs the contract table against the real registry over
// Postgres, in dev mode on loopback, with a schema of its own for each
// behavior. It needs only Postgres: no NATS and no platform.
func TestContractRegistry(t *testing.T) {
	dsn := os.Getenv("DDTE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Fatal("set DDTE_TEST_POSTGRES_DSN to run the registry contract tests")
	}
	runContract(t, func(t *testing.T) subject {
		schema := fmt.Sprintf("contract_%d_%d", os.Getpid(), schemaSeq.Add(1))
		t.Cleanup(func() {
			conn, err := pgx.Connect(context.Background(), dsn)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close(context.Background()) }() // nothing to lose on close
			_, _ = conn.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
		})
		pol := filepath.Join(t.TempDir(), "policy.yaml")
		text := "version: 1\nprincipals:\n" +
			"- {id: agent-a, tenant: platform, tier: operator_managed, agent: true, token_sha256: " + policy.HashToken(tokenA) + "}\n" +
			"- {id: agent-b, tenant: platform, tier: operator_managed, agent: true, token_sha256: " + policy.HashToken(tokenB) + "}\n"
		if err := os.WriteFile(pol, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		cfg := registry.Config{Dev: true, PostgresDSN: dsn, PostgresSchema: schema, PolicyFile: pol, PolicyPoll: time.Minute}
		go func() { done <- registry.Serve(ctx, lis, cfg, slog.New(slog.NewTextHandler(io.Discard, nil))) }()
		t.Cleanup(func() {
			cancel()
			if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("the registry stopped with %v", err)
			}
		})
		dial := func(token string) client.Registry {
			c, err := client.Dial(lis.Addr().String(), client.DialConfig{DevToken: token}, client.Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.Close() })
			return c
		}
		return subject{a: dial(tokenA), b: dial(tokenB)}
	})
}
