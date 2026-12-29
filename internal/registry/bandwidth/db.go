// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// linkRow is a locked row of the links table.
type linkRow struct {
	key      string
	capacity *uint64
	// since is when the link's capacity first fell below what is held on it,
	// nil if it fits (see the capacity hold-down).
	since *time.Time
}

// holdingRow is one reservation's amount on one link.
type holdingRow struct {
	Holding
	link string
}

// reservationRow is a reservation as stored.
type reservationRow struct {
	id       int64
	setup    uint8
	hold     uint8
	end      *time.Time
	revision uint64
	// links is the amount held on each link of the reservation.
	links map[string]uint64
}

// txBody does a request's work inside a transaction that holds the lock on
// every link in rows. It returns the links it found it also needs locked, if
// any; the transaction is then undone and tried again with them locked.
type txBody func(tx pgx.Tx, rows map[string]*linkRow) (expand []string, err error)

// run executes body in a transaction that has locked, in key order, every link
// in lock. It returns the links it locked in the transaction that committed:
// the links the request may have changed, which the caller tells the watchers
// about after the commit and never before. ensure lists links that may not exist yet; their rows are created
// first (INSERT ... ON CONFLICT DO NOTHING), so there is a row to lock and
// reservations can refer to it.
//
// Every request that reads or changes what is held on a link holds that link's
// row lock first, and takes its locks in key order in one statement, so no two
// requests deadlock and every sum a request reads is exact. A request that
// preempts a reservation also holds all of that reservation's links; if it
// finds it needs ones it has not locked, it widens the set and starts again.
func run(ctx context.Context, pool *pgxpool.Pool, ensure, lock []string, body txBody) ([]string, error) {
	set := make(map[string]bool, len(lock))
	for _, k := range lock {
		set[k] = true
	}
	for range maxAttempts {
		expand, touched, err := attempt(ctx, pool, ensure, sortedKeys(set), body)
		switch {
		case err != nil && isRetryable(err):
			continue
		case err != nil:
			return nil, err
		case len(expand) == 0:
			return touched, nil
		}
		for _, k := range expand {
			set[k] = true
		}
	}
	return nil, busy()
}

func attempt(ctx context.Context, pool *pgxpool.Pool, ensure, lock []string, body txBody) (expand, touched []string, err error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("begin: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx) // the transaction is abandoned; nothing to lose
		}
	}()
	if len(ensure) > 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO links (link_key) SELECT unnest($1::text[]) ON CONFLICT DO NOTHING`, ensure); err != nil {
			return nil, nil, fmt.Errorf("create link rows: %w", err)
		}
	}
	rows, err := lockLinks(ctx, tx, lock)
	if err != nil {
		return nil, nil, err
	}
	expand, err = body(tx, rows)
	if err != nil || len(expand) > 0 {
		return expand, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("commit: %w", err)
	}
	committed = true
	touched = make([]string, 0, len(rows))
	for k := range rows {
		touched = append(touched, k)
	}
	sort.Strings(touched)
	return nil, touched, nil
}

// lockLinks locks the rows of keys in key order and returns them. Keys with no
// row are absent from the result.
func lockLinks(ctx context.Context, tx pgx.Tx, keys []string) (map[string]*linkRow, error) {
	rs, err := tx.Query(ctx, `SELECT link_key, capacity_bps, oversubscribed_since FROM links WHERE link_key = ANY($1) ORDER BY link_key FOR UPDATE`, keys)
	if err != nil {
		return nil, fmt.Errorf("lock links: %w", err)
	}
	defer rs.Close()
	out := make(map[string]*linkRow, len(keys))
	for rs.Next() {
		var key string
		var c *int64
		var since *time.Time
		if err := rs.Scan(&key, &c, &since); err != nil {
			return nil, fmt.Errorf("lock links: %w", err)
		}
		row := &linkRow{key: key, since: since}
		if c != nil {
			u := uint64(*c)
			row.capacity = &u
		}
		out[key] = row
	}
	return out, rs.Err()
}

// isRetryable reports a deadlock or serialization failure, which a new attempt
// can get past.
func isRetryable(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == "40P01" || pe.Code == "40001")
}

// isUniqueViolation reports a violation of a unique constraint.
func isUniqueViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// queryer is a pool or a transaction.
type queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ownerLinks returns the links of an owner's reservation, nil if it has none.
// Read without a lock, it only says which links to lock; the transaction reads
// it again once they are held.
func ownerLinks(ctx context.Context, q queryer, o ownerKey) ([]string, error) {
	rs, err := q.Query(ctx, `
		SELECT rl.link_key FROM reservations r JOIN reservation_links rl ON rl.reservation_id = r.id
		WHERE r.owner_kind = $1 AND r.owner_key = $2 ORDER BY rl.link_key`, o.Kind, o.Key)
	if err != nil {
		return nil, fmt.Errorf("read the owner's links: %w", err)
	}
	defer rs.Close()
	var out []string
	for rs.Next() {
		var k string
		if err := rs.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rs.Err()
}

// readReservation reads an owner's reservation, nil if there is none.
func readReservation(ctx context.Context, tx pgx.Tx, o ownerKey) (*reservationRow, error) {
	var r reservationRow
	var setup, hold int16
	var rev int64
	err := tx.QueryRow(ctx, `
		SELECT id, setup_priority, hold_priority, end_time, revision FROM reservations
		WHERE owner_kind = $1 AND owner_key = $2`, o.Kind, o.Key).Scan(&r.id, &setup, &hold, &r.end, &rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the reservation: %w", err)
	}
	r.setup, r.hold, r.revision = uint8(setup), uint8(hold), uint64(rev)
	r.links = map[string]uint64{}
	rs, err := tx.Query(ctx, `SELECT link_key, bandwidth_bps FROM reservation_links WHERE reservation_id = $1`, r.id)
	if err != nil {
		return nil, fmt.Errorf("read the reservation's links: %w", err)
	}
	defer rs.Close()
	for rs.Next() {
		var k string
		var b int64
		if err := rs.Scan(&k, &b); err != nil {
			return nil, err
		}
		r.links[k] = uint64(b)
	}
	return &r, rs.Err()
}

// loadHoldings returns every reservation's amount on each of keys.
func loadHoldings(ctx context.Context, tx pgx.Tx, keys []string) (map[string][]holdingRow, error) {
	rs, err := tx.Query(ctx, `
		SELECT rl.link_key, r.id, r.hold_priority, rl.bandwidth_bps, r.created_at
		FROM reservation_links rl JOIN reservations r ON r.id = rl.reservation_id
		WHERE rl.link_key = ANY($1)`, keys)
	if err != nil {
		return nil, fmt.Errorf("read what is held: %w", err)
	}
	defer rs.Close()
	out := map[string][]holdingRow{}
	for rs.Next() {
		var h holdingRow
		var hold int16
		var b int64
		if err := rs.Scan(&h.link, &h.ID, &hold, &b, &h.Created); err != nil {
			return nil, err
		}
		h.Hold, h.Bps = uint8(hold), uint64(b)
		out[h.link] = append(out[h.link], h)
	}
	return out, rs.Err()
}

// victim is a reservation to preempt.
type victim struct {
	id    int64
	owner ownerKey
	links []string
}

// loadVictims reads the owners and links of the reservations to preempt.
func loadVictims(ctx context.Context, tx pgx.Tx, ids []int64) ([]victim, error) {
	rs, err := tx.Query(ctx, `
		SELECT r.id, r.owner_kind, r.owner_key, array_agg(rl.link_key ORDER BY rl.link_key)
		FROM reservations r JOIN reservation_links rl ON rl.reservation_id = r.id
		WHERE r.id = ANY($1) GROUP BY r.id ORDER BY r.id`, ids)
	if err != nil {
		return nil, fmt.Errorf("read the reservations to preempt: %w", err)
	}
	defer rs.Close()
	var out []victim
	for rs.Next() {
		var v victim
		if err := rs.Scan(&v.id, &v.owner.Kind, &v.owner.Key, &v.links); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rs.Err()
}
