// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package store is ddte-registry's database: the reservations, links,
// association groups, intent templates and color map, in the registry's own
// Postgres schema. This package opens it and applies migrations; the packages
// for each part of the registry use its pool.
package store

import (
	"context"
	"embed"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/segmentrouting/ddte/internal/pgmigrate"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Options configures Open.
type Options struct {
	// DSN is the Postgres connection string. It can hold a password and is
	// never logged.
	DSN string
	// Schema, if set, is created if missing and used as the search path, so
	// deployments and tests can keep the tables apart from other data.
	Schema string
	// Now supplies the current time, so tests need no wall clock. Defaults to
	// time.Now.
	Now func() time.Time
}

// Store is the registry's database. It is safe for concurrent use.
type Store struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

// Open connects, creates the schema if asked, and applies migrations. It fails
// if the database was migrated by a newer version of the software.
func Open(ctx context.Context, o Options) (*Store, error) {
	pool, err := pgmigrate.Open(ctx, o.DSN, o.Schema)
	if err != nil {
		return nil, err
	}
	if err := pgmigrate.Migrate(ctx, pool, migrationFS, "migrations"); err != nil {
		pool.Close()
		return nil, err
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	return &Store{pool: pool, now: now}, nil
}

// Pool is the connection pool, for the packages that read and write the
// registry's tables.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Now is the store's clock.
func (s *Store) Now() time.Time { return s.now() }

// Ping checks that the database answers.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Close releases the connections.
func (s *Store) Close() { s.pool.Close() }
