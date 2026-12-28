// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package registry

import (
	"context"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"
)

// A registry that cannot reach its database must fail to start with an error
// that names the problem and does not leak the connection string.
func TestServeFailsWithoutDatabase(t *testing.T) {
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Port 1 on loopback refuses connections at once.
	cfg := Config{Dev: true, PostgresDSN: "postgres://secretuser:secretpass@127.0.0.1:1/db?connect_timeout=2"}
	err = Serve(ctx, lis, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err == nil || !strings.Contains(err.Error(), "open the registry database") {
		t.Fatalf("err = %v, want a database error", err)
	}
	if strings.Contains(err.Error(), "secretpass") {
		t.Fatalf("the error leaks the DSN password: %v", err)
	}
}
