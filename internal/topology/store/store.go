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
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/pgmigrate"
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

// Open connects, creates the schema if asked, and applies migrations. It fails
// if the database was migrated by a newer version of the software.
func Open(ctx context.Context, o Options) (*Store, error) {
	pool, err := pgmigrate.Open(ctx, o.DSN, o.Schema)
	if err != nil {
		return nil, err
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	if err := pgmigrate.Migrate(ctx, pool, migrationFS, "migrations"); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool, now: now}, nil
}

// Close releases the connections.
func (s *Store) Close() { s.pool.Close() }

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
