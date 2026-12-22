// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package store is the topology graph store: Postgres tables holding the
// current state, an append-only change log that doubles as the outbox for the
// bus, and operator-assigned attribute values.
//
// Sequences are gapless and assigned here, in the transaction that makes the
// change, by incrementing one counter row. v0.1 has a single writer; the row
// lock keeps even a second writer correct, only serialized.
package store

import (
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// ErrTooOld is returned when a consumer asks for changes that the retention
// window has already removed. It must take a new snapshot.
var ErrTooOld = errors.New("requested sequence is older than the retained change log; take a new snapshot")

// ErrAhead is returned when a consumer asks for a sequence the store has not
// reached, which means it holds state from a different store.
var ErrAhead = errors.New("requested sequence is ahead of the store")

// Options configures Open.
type Options struct {
	// DSN is the Postgres connection string.
	DSN string
	// Schema, if set, is created if missing and used as the search path, so
	// tests and deployments can keep the tables apart from other data.
	Schema string
	// Now supplies the recorded time of a change. Defaults to time.Now.
	Now func() time.Time
}

// Store is the topology graph store. It is safe for concurrent use.
type Store struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

var schemaRE = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// Open connects, creates the schema if asked, and applies migrations. It fails
// if the database was migrated by a newer version of the software.
func Open(ctx context.Context, o Options) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(o.DSN)
	if err != nil {
		return nil, fmt.Errorf("parse DSN: %w", err)
	}
	if o.Schema != "" {
		if !schemaRE.MatchString(o.Schema) {
			return nil, fmt.Errorf("schema %q is not a plain lower-case identifier", o.Schema)
		}
		if err := ensureSchema(ctx, o.DSN, o.Schema); err != nil {
			return nil, err
		}
		if cfg.ConnConfig.RuntimeParams == nil {
			cfg.ConnConfig.RuntimeParams = map[string]string{}
		}
		cfg.ConnConfig.RuntimeParams["search_path"] = o.Schema
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	s := &Store{pool: pool, now: now}
	if err := s.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

func ensureSchema(ctx context.Context, dsn, schema string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }() // nothing to lose on close
	if _, err := conn.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+pgx.Identifier{schema}.Sanitize()); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	return nil
}

// Close releases the connections.
func (s *Store) Close() { s.pool.Close() }

func (s *Store) migrate(ctx context.Context) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }() // a no-op after Commit
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version int PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	// Two instances starting together must not both migrate.
	if _, err := tx.Exec(ctx, `LOCK TABLE schema_migrations IN EXCLUSIVE MODE`); err != nil {
		return err
	}
	var current int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(max(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return err
	}
	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return err
	}
	var versions []int
	files := map[int]string{}
	for _, e := range entries {
		v, err := strconv.Atoi(e.Name()[:3])
		if err != nil {
			return fmt.Errorf("migration %q: name must start with a three-digit version", e.Name())
		}
		versions = append(versions, v)
		files[v] = e.Name()
	}
	sort.Ints(versions)
	if current > versions[len(versions)-1] {
		return fmt.Errorf("database is at schema version %d, newer than this software (%d)", current, versions[len(versions)-1])
	}
	for _, v := range versions {
		if v <= current {
			continue
		}
		sql, err := migrationFS.ReadFile("migrations/" + files[v])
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

// Sequence returns the last sequence assigned, 0 for an empty store.
func (s *Store) Sequence(ctx context.Context) (uint64, error) {
	var seq int64
	if err := s.pool.QueryRow(ctx, `SELECT sequence FROM topology_meta`).Scan(&seq); err != nil {
		return 0, err
	}
	return uint64(seq), nil
}

// --- Element identity and hashing ---------------------------------------------

// Element kinds as stored.
const (
	kindNode    = "node"
	kindBgpNode = "bgp_node"
	kindPrefix  = "prefix"
	kindLink    = "link"
	kindPeering = "bgp_peering_link"
	kindAdvert  = "prefix_advertisement"
)

// kindAndKey returns the stored kind and the element's key.
func kindAndKey(e *topologypb.Element) (kind, key string, err error) {
	switch k := e.GetKind().(type) {
	case *topologypb.Element_Node:
		return kindNode, k.Node.GetKey(), nil
	case *topologypb.Element_BgpNode:
		return kindBgpNode, k.BgpNode.GetKey(), nil
	case *topologypb.Element_Prefix:
		return kindPrefix, k.Prefix.GetKey(), nil
	case *topologypb.Element_Link:
		return kindLink, k.Link.GetKey(), nil
	case *topologypb.Element_BgpPeeringLink:
		return kindPeering, k.BgpPeeringLink.GetKey(), nil
	case *topologypb.Element_PrefixAdvertisement:
		return kindAdvert, k.PrefixAdvertisement.GetKey(), nil
	}
	return "", "", errors.New("element has no kind")
}

// attributable lists the kinds whose message has an operator attributes map.
var attributable = []string{kindNode, kindBgpNode, kindPrefix, kindLink, kindPeering}

var marshal = proto.MarshalOptions{Deterministic: true}

// hashOf hashes an element's deterministic encoding. It is stable for one
// version of the generated code; after an upgrade a hash may differ for an
// unchanged element, which costs one redundant change, never a wrong one.
func hashOf(b []byte) []byte {
	h := sha256.Sum256(b)
	return h[:]
}

func layerInts(l []topologypb.Layer) []int16 {
	out := make([]int16, len(l))
	for i, x := range l {
		out[i] = int16(x)
	}
	return out
}
