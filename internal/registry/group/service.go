// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package group

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/durationpb"

	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/caller"
	"github.com/segmentrouting/ddte/internal/registry/store"
)

// designateAttempts bounds the retries when a designation is pruned between
// the statement that lost and the read of the holder. In practice one pass
// answers.
const designateAttempts = 3

// Service is the group registry's gRPC service: Designate, Renew and
// GetDesignation. Every time comes from the store's clock, passed to SQL as a
// parameter, so a test that moves the clock moves everything.
type Service struct {
	registrypb.UnimplementedGroupServiceServer
	pool    *pgxpool.Pool
	now     func() time.Time
	log     *slog.Logger
	opts    Options
	metrics *Metrics
}

// New returns a Service over st with the default options.
func New(st *store.Store, log *slog.Logger) *Service { return NewWith(st, log, Options{}) }

// NewWith returns a Service over st.
func NewWith(st *store.Store, log *slog.Logger, opts Options) *Service {
	return &Service{pool: st.Pool(), now: st.Now, log: log, opts: opts.withDefaults(), metrics: NewMetrics()}
}

// Metrics returns the service's counters.
func (s *Service) Metrics() *Metrics { return s.metrics }

// designateSQL makes the asker the designated agent in one statement: it
// inserts the designation, or takes over a row whose lease has lapsed, or
// extends the row of the agent that already holds it (same identity and same
// address). It returns a row only if the asker now holds the group; no row
// means another agent holds it. There is no read before the write, so two
// agents asking at once cannot both win. The prev subquery only tells the
// counters a takeover from an extension.
//
// $1 tenant, $2 type, $3 id, $4 address, $5 identity, $6 now, $7 expires_at.
const designateSQL = `
WITH prev AS (
	SELECT designated_identity, designated_agent FROM association_groups
	WHERE tenant = $1 AND type = $2 AND id = $3)
INSERT INTO association_groups AS g
	(tenant, type, id, designated_agent, designated_identity, designated_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (tenant, type, id) DO UPDATE SET
	designated_agent    = EXCLUDED.designated_agent,
	designated_identity = EXCLUDED.designated_identity,
	designated_at       = CASE WHEN g.designated_identity = EXCLUDED.designated_identity
	                            AND g.designated_agent = EXCLUDED.designated_agent
	                       THEN g.designated_at ELSE EXCLUDED.designated_at END,
	expires_at          = EXCLUDED.expires_at
WHERE g.expires_at <= $6
	OR (g.designated_identity = EXCLUDED.designated_identity AND g.designated_agent = EXCLUDED.designated_agent)
RETURNING (xmax = 0),
	EXISTS (SELECT 1 FROM prev WHERE designated_identity = $5 AND designated_agent = $4)`

// Designate makes the asking agent the designated TE agent of the group if it
// has none or its lease has lapsed, atomically, and otherwise returns the
// current holder. The holder asking again keeps the designation and extends
// it. The designation is bound to the caller's identity as well as its
// address.
func (s *Service) Designate(ctx context.Context, req *registrypb.DesignateRequest) (*registrypb.DesignateResponse, error) {
	k, err := validateKey(req.GetKey())
	if err != nil {
		return nil, err
	}
	if err := validateAddress(req.GetAgentAddress()); err != nil {
		return nil, err
	}
	who := caller.Identity(ctx)
	addr := req.GetAgentAddress()
	resp := &registrypb.DesignateResponse{RenewInterval: durationpb.New(s.opts.Lease / 3)}

	for i := 0; i < designateAttempts; i++ {
		now := s.now()
		var inserted, heldBefore bool
		err := s.pool.QueryRow(ctx, designateSQL, k.tenant, int16(k.typ), k.id, addr, who, now, now.Add(s.opts.Lease)).
			Scan(&inserted, &heldBefore)
		switch {
		case err == nil:
			s.metrics.add(func(m *Snapshot) {
				switch {
				case inserted:
					m.Granted++
				case !heldBefore:
					m.Takeovers++
				}
			})
			if !heldBefore {
				s.log.Info("association group designated", "tenant", k.tenant, "type", k.typ.String(), "id", k.id,
					"agent", who, "takeover", !inserted)
			}
			resp.DesignatedAgentAddress, resp.DesignatedByCaller = addr, true
			return resp, nil
		case !errors.Is(err, pgx.ErrNoRows):
			return nil, fmt.Errorf("designate: %w", err)
		}
		// Another agent holds the group: say who.
		var holder string
		err = s.pool.QueryRow(ctx, `
			SELECT designated_agent FROM association_groups WHERE tenant = $1 AND type = $2 AND id = $3`,
			k.tenant, int16(k.typ), k.id).Scan(&holder)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // pruned between the two statements: ask again
		}
		if err != nil {
			return nil, fmt.Errorf("read the designation: %w", err)
		}
		resp.DesignatedAgentAddress = holder
		return resp, nil
	}
	return nil, fmt.Errorf("designate: the designation kept changing; retry")
}

// Renew extends the designation and reports held = true if the caller still
// holds it: both its identity and its address match the stored designation, so
// an agent cannot renew another's by sending its address. That includes a
// lease that has passed with no one having taken over yet. It reports false
// once another agent holds the group or if there is no designation, and never
// creates one.
func (s *Service) Renew(ctx context.Context, req *registrypb.RenewRequest) (*registrypb.RenewResponse, error) {
	k, err := validateKey(req.GetKey())
	if err != nil {
		return nil, err
	}
	if err := validateAddress(req.GetAgentAddress()); err != nil {
		return nil, err
	}
	now := s.now()
	tag, err := s.pool.Exec(ctx, `
		UPDATE association_groups SET expires_at = $6
		WHERE tenant = $1 AND type = $2 AND id = $3 AND designated_agent = $4 AND designated_identity = $5`,
		k.tenant, int16(k.typ), k.id, req.GetAgentAddress(), caller.Identity(ctx), now.Add(s.opts.Lease))
	if err != nil {
		return nil, fmt.Errorf("renew: %w", err)
	}
	held := tag.RowsAffected() == 1
	s.metrics.add(func(m *Snapshot) {
		if held {
			m.RenewalsHeld++
		} else {
			m.RenewalsLost++
		}
	})
	return &registrypb.RenewResponse{Held: held}, nil
}

// GetDesignation returns the holder's address, unset if the group has no
// designation or its lease has expired (now >= expires_at).
func (s *Service) GetDesignation(ctx context.Context, req *registrypb.GetDesignationRequest) (*registrypb.GetDesignationResponse, error) {
	k, err := validateKey(req.GetKey())
	if err != nil {
		return nil, err
	}
	var addr string
	err = s.pool.QueryRow(ctx, `
		SELECT designated_agent FROM association_groups
		WHERE tenant = $1 AND type = $2 AND id = $3 AND expires_at > $4`,
		k.tenant, int16(k.typ), k.id, s.now()).Scan(&addr)
	if errors.Is(err, pgx.ErrNoRows) {
		return &registrypb.GetDesignationResponse{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get the designation: %w", err)
	}
	return &registrypb.GetDesignationResponse{DesignatedAgentAddress: &addr}, nil
}

// Sweep deletes designations that expired more than the retention ago, in
// batches. The bandwidth registry's sweep calls it, so one timer drives all the
// registry's housekeeping.
func (s *Service) Sweep(ctx context.Context, now time.Time) error {
	cutoff := now.Add(-s.opts.Retention)
	for {
		tag, err := s.pool.Exec(ctx, `
			DELETE FROM association_groups WHERE (tenant, type, id) IN (
				SELECT tenant, type, id FROM association_groups
				WHERE expires_at < $1 ORDER BY expires_at LIMIT $2)`,
			cutoff, s.opts.BatchSize)
		if err != nil {
			return fmt.Errorf("delete old designations: %w", err)
		}
		n := int(tag.RowsAffected())
		s.metrics.add(func(m *Snapshot) { m.Pruned += uint64(n) })
		if n < s.opts.BatchSize {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}
