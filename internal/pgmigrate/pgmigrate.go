// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package pgmigrate opens a Postgres pool in its own schema and applies
// numbered SQL migrations, so every DDTE store (the topology store and the
// registry's) migrates the same way.
package pgmigrate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var schemaRE = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// Open connects a pool. If schema is set it is created if missing and used as
// the search path, so tests and deployments can keep the tables apart from
// other data. The DSN can hold a password and is never put in an error.
func Open(ctx context.Context, dsn, schema string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse DSN: %w", err)
	}
	if schema != "" {
		if !schemaRE.MatchString(schema) {
			return nil, fmt.Errorf("schema %q is not a plain lower-case identifier", schema)
		}
		if err := ensureSchema(ctx, dsn, schema); err != nil {
			return nil, err
		}
		if cfg.ConnConfig.RuntimeParams == nil {
			cfg.ConnConfig.RuntimeParams = map[string]string{}
		}
		cfg.ConnConfig.RuntimeParams["search_path"] = schema
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	return pool, nil
}

func ensureSchema(ctx context.Context, dsn, schema string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }() // nothing to lose on close
	_, err = conn.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+pgx.Identifier{schema}.Sanitize())
	// Two instances creating the same schema at once can both pass IF NOT
	// EXISTS; the loser gets a duplicate-key or duplicate-schema error, and the
	// schema exists, which is what it wanted.
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "23505" || pgErr.Code == "42P06") {
		return nil
	}
	if err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	return nil
}

// Migrate applies the files in dir of fsys that the database has not seen.
// Each is named with a three-digit version first, such as 001_init.sql, and
// runs in one transaction with its version row. Two instances starting
// together do not both migrate, and a database already at a newer version than
// the software knows is refused.
func Migrate(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS, dir string) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }() // a no-op after Commit
	// Two instances starting together must not both migrate. The advisory lock
	// comes first: CREATE TABLE IF NOT EXISTS can itself fail when two
	// instances create the table at once, so a lock on that table is too late.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('ddte.migrate.' || current_schema()))`); err != nil {
		return fmt.Errorf("lock for migration: %w", err)
	}
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version int PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	var current int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(max(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return err
	}
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return err
	}
	var versions []int
	files := map[int]string{}
	for _, e := range entries {
		if len(e.Name()) < 3 || !strings.HasSuffix(e.Name(), ".sql") {
			return fmt.Errorf("migration %q: name must start with a three-digit version and end in .sql", e.Name())
		}
		v, err := strconv.Atoi(e.Name()[:3])
		if err != nil {
			return fmt.Errorf("migration %q: name must start with a three-digit version", e.Name())
		}
		versions = append(versions, v)
		files[v] = e.Name()
	}
	if len(versions) == 0 {
		return fmt.Errorf("no migrations in %s", dir)
	}
	sort.Ints(versions)
	if current > versions[len(versions)-1] {
		return fmt.Errorf("database is at schema version %d, newer than this software (%d)", current, versions[len(versions)-1])
	}
	for _, v := range versions {
		if v <= current {
			continue
		}
		sql, err := fs.ReadFile(fsys, dir+"/"+files[v])
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			return fmt.Errorf("migration %d: %w", v, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, v); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
