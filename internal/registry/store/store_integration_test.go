// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package store

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
)

// The tests need a Postgres given as DDTE_TEST_POSTGRES_DSN. Each test works
// in its own schema.
const dsnEnv = "DDTE_TEST_POSTGRES_DSN"

var schemaCounter atomic.Int64

func dsn(t *testing.T) string {
	t.Helper()
	d := os.Getenv(dsnEnv)
	if d == "" {
		t.Fatalf("set %s to run the registry store integration tests", dsnEnv)
	}
	return d
}

// newSchema returns a schema name unique to this test and drops it at the end.
func newSchema(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("reg_%d_%d", os.Getpid(), schemaCounter.Add(1))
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

func openIn(t *testing.T, schema string) *Store {
	t.Helper()
	s, err := Open(context.Background(), Options{DSN: dsn(t), Schema: schema})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func exec(t *testing.T, s *Store, sql string, args ...any) error {
	t.Helper()
	_, err := s.Pool().Exec(context.Background(), sql, args...)
	return err
}

func TestMigrationsApplyOnceAndRefuseANewerDatabase(t *testing.T) {
	schema := newSchema(t)
	s := openIn(t, schema)
	if err := exec(t, s, `INSERT INTO links (link_key) VALUES ('l1')`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s = openIn(t, schema) // reopening migrates nothing and keeps the data
	var n int
	if err := s.Pool().QueryRow(context.Background(), `SELECT count(*) FROM links`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("links after reopening = %d, %v; want 1", n, err)
	}
	var versions int
	if err := s.Pool().QueryRow(context.Background(), `SELECT count(*) FROM schema_migrations`).Scan(&versions); err != nil || versions != 3 {
		t.Fatalf("migration rows = %d, %v; want 3", versions, err)
	}

	if err := exec(t, s, `INSERT INTO schema_migrations (version) VALUES (999)`); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), Options{DSN: dsn(t), Schema: schema}); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("opening a newer database = %v, want a refusal", err)
	}
	if _, err := Open(context.Background(), Options{DSN: dsn(t), Schema: "Bad-Name"}); err == nil {
		t.Fatal("expected a refusal for a schema name that is not a plain identifier")
	}
}

// Two registries starting together must migrate once, not fail on the second.
func TestConcurrentOpensMigrateOnce(t *testing.T) {
	schema := newSchema(t)
	var wg sync.WaitGroup
	errs := make([]error, 4)
	stores := make([]*Store, 4)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stores[i], errs[i] = Open(context.Background(), Options{DSN: dsn(t), Schema: schema})
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		defer stores[i].Close()
	}
	var versions int
	if err := stores[0].Pool().QueryRow(context.Background(), `SELECT count(*) FROM schema_migrations`).Scan(&versions); err != nil || versions != 3 {
		t.Fatalf("migration rows = %d, %v; want 3", versions, err)
	}
}

// The schema itself rejects what the registry must never hold, so a bug in a
// later package cannot store it.
func TestSchemaConstraints(t *testing.T) {
	s := openIn(t, newSchema(t))
	if err := exec(t, s, `INSERT INTO links (link_key, capacity_bps) VALUES ('l1', 1000)`); err != nil {
		t.Fatal(err)
	}
	const ins = `INSERT INTO reservations (owner_kind, owner_key, setup_priority, hold_priority) VALUES ($1, $2, $3, $4)`
	tests := []struct {
		name    string
		sql     string
		args    []any
		wantErr bool
	}{
		{"a valid reservation", ins, []any{"sr_policy", "h|1|e", 3, 2}, false},
		{"the same priority for setup and hold", ins, []any{"path_class", "c1", 4, 4}, false},
		{"hold weaker than setup", ins, []any{"path_class", "c2", 2, 3}, true},
		{"priority above 7", ins, []any{"path_class", "c3", 8, 7}, true},
		{"an unknown owner kind", ins, []any{"agent", "a", 1, 1}, true},
		{"an empty owner key", ins, []any{"path_class", "", 1, 1}, true},
		{"the same owner twice", ins, []any{"sr_policy", "h|1|e", 1, 1}, true},
		{"negative capacity", `INSERT INTO links (link_key, capacity_bps) VALUES ('l2', -1)`, nil, true},
		{"a link with unknown capacity", `INSERT INTO links (link_key) VALUES ('l3')`, nil, false},
		{"an end time before the start", `INSERT INTO reservations (owner_kind, owner_key, setup_priority, hold_priority, start_time, end_time)
			VALUES ('path_class', 'c4', 1, 1, now(), now() - interval '1 hour')`, nil, true},
		{"bandwidth on an unknown link", `INSERT INTO reservation_links (reservation_id, link_key, bandwidth_bps)
			SELECT id, 'nope', 1 FROM reservations LIMIT 1`, nil, true},
		{"color zero", `INSERT INTO intent_templates (name, template) VALUES ('t', ''::bytea);
			INSERT INTO color_entries (color, template_name, entry) VALUES (0, 't', ''::bytea)`, nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := exec(t, s, tc.sql, tc.args...)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error: %v", err, tc.wantErr)
			}
		})
	}
}

func TestATemplateInUseCannotBeDeleted(t *testing.T) {
	s := openIn(t, newSchema(t))
	for _, q := range []string{
		`INSERT INTO intent_templates (name, template) VALUES ('low-latency', ''::bytea)`,
		`INSERT INTO color_entries (color, template_name, entry) VALUES (100, 'low-latency', ''::bytea)`,
	} {
		if err := exec(t, s, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := exec(t, s, `DELETE FROM intent_templates WHERE name = 'low-latency'`); err == nil {
		t.Fatal("deleted a template a color uses")
	}
	if err := exec(t, s, `DELETE FROM color_entries WHERE color = 100`); err != nil {
		t.Fatal(err)
	}
	if err := exec(t, s, `DELETE FROM intent_templates WHERE name = 'low-latency'`); err != nil {
		t.Fatalf("delete after the color went: %v", err)
	}
}

func TestDeletingAReservationDeletesItsLinks(t *testing.T) {
	s := openIn(t, newSchema(t))
	for _, q := range []string{
		`INSERT INTO links (link_key, capacity_bps) VALUES ('l1', 10)`,
		`INSERT INTO reservations (id, owner_kind, owner_key, setup_priority, hold_priority) VALUES (1, 'path_class', 'c', 1, 1)`,
		`INSERT INTO reservation_links (reservation_id, link_key, bandwidth_bps) VALUES (1, 'l1', 5)`,
		`DELETE FROM reservations WHERE id = 1`,
	} {
		if err := exec(t, s, q); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := s.Pool().QueryRow(context.Background(), `SELECT count(*) FROM reservation_links`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("reservation_links = %d, %v; want 0", n, err)
	}
}
