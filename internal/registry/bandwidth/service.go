// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/store"
)

// AgentMetadata is the gRPC metadata key a caller names itself in. It is the
// dev-mode identity, trusted as stated: until the registry authenticates
// callers (roadmap 20, package 6) it takes the name from the call. Each change
// is logged with it, and it is stored as the reservation's last_changed_by.
const AgentMetadata = "x-ddte-agent"

// devAgent is the name recorded when a caller gives none.
const devAgent = "dev"

// Service is the bandwidth registry's gRPC service: Reserve, Resize, Move,
// Release and Confirm. WatchAvailable and WatchPreemptions arrive with the
// streams (roadmap 20, package 3) and answer UNIMPLEMENTED until then.
type Service struct {
	registrypb.UnimplementedBandwidthServiceServer
	pool    *pgxpool.Pool
	now     func() time.Time
	log     *slog.Logger
	metrics *Metrics
	opts    Options
	hub     *hub
	events  *eventBus
}

// New returns the service over the registry's database, with the default
// options. The store's clock stamps every time the service writes.
func New(st *store.Store, log *slog.Logger) *Service {
	return NewWith(st, log, Options{})
}

// NewWith is New with options; a zero field takes its default. The streams and
// the sweep work only while Run is running.
func NewWith(st *store.Store, log *slog.Logger, opts Options) *Service {
	s := &Service{pool: st.Pool(), now: st.Now, log: log, metrics: NewMetrics(), opts: opts.withDefaults()}
	s.hub = newHub(s, s.opts.WatcherMaxLinks)
	s.events = newEventBus(s.opts.EventBuffer)
	return s
}

// apply runs body as run does and, only after the transaction committed, tells
// the watchers which links it locked and the preemption stream which
// reservations it released. A transaction that rolls back, or is retried,
// tells no one, and nothing is ever told from inside a transaction. The body
// puts the events it wrote in oc.events, which it resets at the start of each
// attempt.
func (s *Service) apply(ctx context.Context, oc *outcome, ensure, lock []string, body txBody) error {
	touched, err := run(ctx, s.pool, ensure, lock, body)
	if err != nil {
		return err
	}
	s.hub.touched(touched)
	s.metrics.watchersDroppedN(s.events.publish(oc.events))
	return nil
}

// Metrics returns the service's counters.
func (s *Service) Metrics() *Metrics { return s.metrics }

// agentName is the calling agent's name: the dev-mode metadata value if it is
// a short printable string, else devAgent.
func agentName(ctx context.Context) string {
	md, _ := metadata.FromIncomingContext(ctx)
	v := md.Get(AgentMetadata)
	if len(v) == 0 {
		return devAgent
	}
	name := strings.TrimSpace(v[0])
	if name == "" || len(name) > MaxAgentNameBytes {
		return devAgent
	}
	for _, r := range name {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) {
			return devAgent
		}
	}
	return name
}

// Reserve reserves bandwidth on every link of the request or none. It is
// refused, with a LinkShortfall for every link that lacks capacity, if any link
// cannot take it even after preempting every weaker reservation; otherwise it
// preempts what it needs, weakest first, and grants. An owner that already
// holds a reservation is refused with ALREADY_EXISTS: Resize or Move changes it.
func (s *Service) Reserve(ctx context.Context, req *registrypb.ReserveRequest) (*registrypb.ReserveResponse, error) {
	agent := agentName(ctx)
	owner, err := canonicalOwner(req.GetOwner())
	if err != nil {
		return nil, invalid(err.Error())
	}
	links, err := validateLinks(req.GetLinks())
	if err != nil {
		return nil, err
	}
	if err := validatePriorities(req.GetSetupPriority(), req.GetHoldPriority()); err != nil {
		return nil, err
	}
	now := s.now()
	end, err := validateTimes(req.GetStartTime(), req.GetEndTime(), now)
	if err != nil {
		return nil, err
	}
	setup, hold := uint8(req.GetSetupPriority()), uint8(req.GetHoldPriority())

	var resp *registrypb.ReserveResponse
	var oc outcome
	keys := linkKeys(links)
	err = s.apply(ctx, &oc, keys, keys, func(tx pgx.Tx, rows map[string]*linkRow) ([]string, error) {
		resp, oc = nil, outcome{method: "Reserve", agent: agent}
		if cur, err := readReservation(ctx, tx, owner); err != nil {
			return nil, err
		} else if cur != nil {
			return nil, alreadyExists("the owner already holds a reservation; use Resize or Move")
		}
		a, err := s.admit(ctx, tx, rows, setup, links, nil, 0, agent, now, &oc)
		if err != nil || len(a.expand) > 0 {
			return a.expand, err
		}
		if !a.plan.Admitted() {
			resp = &registrypb.ReserveResponse{Outcome: &registrypb.ReserveResponse_Refusal{Refusal: refusal(a.plan)}}
			return nil, nil
		}
		if err := s.preempt(ctx, tx, a.victims, &setup, agent, now, &oc); err != nil {
			return nil, err
		}
		oc.preemptions = len(a.victims)
		if _, err := tx.Exec(ctx, `
			INSERT INTO reservations (owner_kind, owner_key, setup_priority, hold_priority, end_time, revision, last_changed_by, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, 1, $6, $7, $7)`, owner.Kind, owner.Key, setup, hold, end, agent, now); err != nil {
			if isUniqueViolation(err) {
				return nil, alreadyExists("the owner already holds a reservation; use Resize or Move")
			}
			return nil, fmt.Errorf("insert the reservation: %w", err)
		}
		if err := insertLinks(ctx, tx, owner, links); err != nil {
			return nil, err
		}
		oc.admitted = true
		resp = &registrypb.ReserveResponse{Outcome: &registrypb.ReserveResponse_Reservation{
			Reservation: reservationMsg(owner, links, setup, hold, end, 1, agent)}}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	s.finish("Reserve", agent, owner, oc)
	return resp, nil
}

// Resize changes the amount on every link of a reservation, atomically. The
// request names exactly the reservation's links; Move changes which links. A
// smaller amount always succeeds. A larger one is admitted like Reserve, at the
// reservation's setup priority, preempting weaker reservations if it must.
func (s *Service) Resize(ctx context.Context, req *registrypb.ResizeRequest) (*registrypb.ResizeResponse, error) {
	agent := agentName(ctx)
	owner, err := canonicalOwner(req.GetOwner())
	if err != nil {
		return nil, invalid(err.Error())
	}
	links, err := validateLinks(req.GetLinks())
	if err != nil {
		return nil, err
	}
	cur, err := ownerLinks(ctx, s.pool, owner)
	if err != nil {
		return nil, err
	}
	if cur == nil {
		return nil, notFound("the owner holds no reservation")
	}
	now := s.now()

	var resp *registrypb.ResizeResponse
	var oc outcome
	err = s.apply(ctx, &oc, nil, append(linkKeys(links), cur...), func(tx pgx.Tx, rows map[string]*linkRow) ([]string, error) {
		resp, oc = nil, outcome{method: "Resize", agent: agent}
		res, err := readReservation(ctx, tx, owner)
		if err != nil {
			return nil, err
		}
		if res == nil {
			return nil, notFound("the owner holds no reservation")
		}
		if exp := missing(res.links, rows); len(exp) > 0 {
			return exp, nil
		}
		if !sameLinks(res.links, links) {
			return nil, invalid("Resize must name exactly the links of the reservation; use Move to change them")
		}
		a, err := s.admit(ctx, tx, rows, res.setup, links, res.links, res.id, agent, now, &oc)
		if err != nil || len(a.expand) > 0 {
			return a.expand, err
		}
		if !a.plan.Admitted() {
			resp = &registrypb.ResizeResponse{Outcome: &registrypb.ResizeResponse_Refusal{Refusal: refusal(a.plan)}}
			return nil, nil
		}
		if err := s.preempt(ctx, tx, a.victims, &res.setup, agent, now, &oc); err != nil {
			return nil, err
		}
		oc.preemptions = len(a.victims)
		if _, err := tx.Exec(ctx, `
			UPDATE reservation_links rl SET bandwidth_bps = v.bps
			FROM unnest($2::text[], $3::bigint[]) AS v(key, bps)
			WHERE rl.reservation_id = $1 AND rl.link_key = v.key`, res.id, linkKeys(links), amounts(links)); err != nil {
			return nil, fmt.Errorf("resize: %w", err)
		}
		rev, err := bump(ctx, tx, res.id, agent, now)
		if err != nil {
			return nil, err
		}
		oc.admitted = true
		resp = &registrypb.ResizeResponse{Outcome: &registrypb.ResizeResponse_Reservation{
			Reservation: reservationMsg(owner, links, res.setup, res.hold, res.end, rev, agent)}}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	s.finish("Resize", agent, owner, oc)
	return resp, nil
}

// Move is make before break. It admits the new links at the reservation's
// setup priority while the old ones are still held, counting a link the two
// paths share once, and only then releases the old links, so the reservation
// is never without bandwidth. A Move the new links cannot hold is refused and
// leaves the old reservation as it was.
func (s *Service) Move(ctx context.Context, req *registrypb.MoveRequest) (*registrypb.MoveResponse, error) {
	agent := agentName(ctx)
	owner, err := canonicalOwner(req.GetOwner())
	if err != nil {
		return nil, invalid(err.Error())
	}
	links, err := validateLinks(req.GetNewLinks())
	if err != nil {
		return nil, err
	}
	cur, err := ownerLinks(ctx, s.pool, owner)
	if err != nil {
		return nil, err
	}
	if cur == nil {
		return nil, notFound("the owner holds no reservation")
	}
	now := s.now()

	var resp *registrypb.MoveResponse
	var oc outcome
	keys := linkKeys(links)
	err = s.apply(ctx, &oc, keys, append(append([]string{}, keys...), cur...), func(tx pgx.Tx, rows map[string]*linkRow) ([]string, error) {
		resp, oc = nil, outcome{method: "Move", agent: agent}
		res, err := readReservation(ctx, tx, owner)
		if err != nil {
			return nil, err
		}
		if res == nil {
			return nil, notFound("the owner holds no reservation")
		}
		if exp := missing(res.links, rows); len(exp) > 0 {
			return exp, nil
		}
		a, err := s.admit(ctx, tx, rows, res.setup, links, res.links, res.id, agent, now, &oc)
		if err != nil || len(a.expand) > 0 {
			return a.expand, err
		}
		if !a.plan.Admitted() {
			resp = &registrypb.MoveResponse{Outcome: &registrypb.MoveResponse_Refusal{Refusal: refusal(a.plan)}}
			return nil, nil
		}
		if err := s.preempt(ctx, tx, a.victims, &res.setup, agent, now, &oc); err != nil {
			return nil, err
		}
		oc.preemptions = len(a.victims)
		if _, err := tx.Exec(ctx, `DELETE FROM reservation_links WHERE reservation_id = $1`, res.id); err != nil {
			return nil, fmt.Errorf("release the old links: %w", err)
		}
		if err := insertLinksByID(ctx, tx, res.id, links); err != nil {
			return nil, err
		}
		rev, err := bump(ctx, tx, res.id, agent, now)
		if err != nil {
			return nil, err
		}
		oc.admitted = true
		resp = &registrypb.MoveResponse{Outcome: &registrypb.MoveResponse_Reservation{
			Reservation: reservationMsg(owner, links, res.setup, res.hold, res.end, rev, agent)}}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	s.finish("Move", agent, owner, oc)
	return resp, nil
}

// Release releases an owner's reservation. It is idempotent: an owner with no
// reservation succeeds. The reason is logged.
func (s *Service) Release(ctx context.Context, req *registrypb.ReleaseRequest) (*registrypb.ReleaseResponse, error) {
	agent := agentName(ctx)
	owner, err := canonicalOwner(req.GetOwner())
	if err != nil {
		return nil, invalid(err.Error())
	}
	cur, err := ownerLinks(ctx, s.pool, owner)
	if err != nil {
		return nil, err
	}
	oc := outcome{method: "Release", agent: agent}
	if cur != nil {
		err = s.apply(ctx, &oc, nil, cur, func(tx pgx.Tx, rows map[string]*linkRow) ([]string, error) {
			res, err := readReservation(ctx, tx, owner)
			if err != nil || res == nil {
				return nil, err
			}
			if exp := missing(res.links, rows); len(exp) > 0 {
				return exp, nil
			}
			if _, err := tx.Exec(ctx, `DELETE FROM reservations WHERE id = $1`, res.id); err != nil {
				return nil, fmt.Errorf("release: %w", err)
			}
			return nil, nil
		})
		if err != nil {
			return nil, err
		}
	}
	s.log.Info("reservation released", "agent", agent, "owner", owner.String(), "reason", req.GetReason().String(), "held", cur != nil)
	s.metrics.record(oc)
	return &registrypb.ReleaseResponse{}, nil
}

// Confirm changes nothing. After a headend replays to a new agent, the agent
// lists the reservations it kept; the registry says which it holds and which it
// does not, and the agent requests the missing ones again. Each owner is
// listed once, in the first form given.
func (s *Service) Confirm(ctx context.Context, req *registrypb.ConfirmRequest) (*registrypb.ConfirmResponse, error) {
	agent := agentName(ctx)
	if len(req.GetOwners()) > MaxConfirmOwners {
		return nil, invalid(fmt.Sprintf("the request lists %d owners; the most allowed is %d", len(req.GetOwners()), MaxConfirmOwners))
	}
	var order []ownerKey
	seen := map[ownerKey]bool{}
	for i, o := range req.GetOwners() {
		k, err := canonicalOwner(o)
		if err != nil {
			return nil, invalid(fmt.Sprintf("owner %d: %v", i, err))
		}
		if !seen[k] {
			seen[k] = true
			order = append(order, k)
		}
	}
	kinds, keys := make([]string, len(order)), make([]string, len(order))
	for i, k := range order {
		kinds[i], keys[i] = k.Kind, k.Key
	}
	rs, err := s.pool.Query(ctx, `
		SELECT owner_kind, owner_key FROM reservations
		WHERE (owner_kind, owner_key) IN (SELECT * FROM unnest($1::text[], $2::text[]))`, kinds, keys)
	if err != nil {
		return nil, fmt.Errorf("confirm: %w", err)
	}
	defer rs.Close()
	held := map[ownerKey]bool{}
	for rs.Next() {
		var k ownerKey
		if err := rs.Scan(&k.Kind, &k.Key); err != nil {
			return nil, err
		}
		held[k] = true
	}
	if err := rs.Err(); err != nil {
		return nil, err
	}
	resp := &registrypb.ConfirmResponse{}
	for _, k := range order {
		o, err := k.owner()
		if err != nil {
			return nil, err
		}
		if held[k] {
			resp.Confirmed = append(resp.Confirmed, o)
		} else {
			resp.Missing = append(resp.Missing, o)
		}
	}
	s.log.Info("reservations confirmed", "agent", agent, "confirmed", len(resp.Confirmed), "missing", len(resp.Missing))
	s.metrics.record(outcome{method: "Confirm", agent: agent})
	return resp, nil
}

// admission is what admit found.
type admission struct {
	plan    Plan
	victims []victim
	// expand lists links the request must lock before it can go on.
	expand []string
}

// admit applies the capacity reports of the request, then plans its admission:
// links is the request in key order, own what the requester holds now (nil for
// a new reservation) and ownerID its reservation (0 for none). A refusal still
// commits the capacity reports, which are facts about the links whatever
// happens to the request.
func (s *Service) admit(ctx context.Context, tx pgx.Tx, rows map[string]*linkRow, setup uint8, links []linkReq, own map[string]uint64, ownerID int64, agent string, now time.Time, oc *outcome) (admission, error) {
	changed := map[string]bool{}
	for _, l := range links {
		row := rows[l.Key]
		if row == nil {
			return admission{}, fmt.Errorf("link %q has no row after the lock", l.Key)
		}
		if l.Capacity == nil || (row.capacity != nil && *row.capacity == *l.Capacity) {
			continue
		}
		if _, err := tx.Exec(ctx, `
			UPDATE links SET capacity_bps = $2, capacity_changed_at = $3, capacity_reported_by = $4, capacity_changes = capacity_changes + 1
			WHERE link_key = $1`, l.Key, int64(*l.Capacity), now, agent); err != nil {
			return admission{}, fmt.Errorf("record capacity: %w", err)
		}
		c := *l.Capacity
		row.capacity = &c
		changed[l.Key] = true
		oc.capacityChanges++
	}

	held, err := loadHoldings(ctx, tx, linkKeys(links))
	if err != nil {
		return admission{}, err
	}
	states := make([]LinkState, 0, len(links))
	for _, l := range links {
		st := LinkState{Key: l.Key, Capacity: rows[l.Key].capacity, Own: own[l.Key], Want: l.Bps}
		var all uint64
		for _, h := range held[l.Key] {
			all += h.Bps
			if h.ID != ownerID {
				st.Others = append(st.Others, h.Holding)
			}
		}
		if changed[l.Key] {
			if err := setShortfall(ctx, tx, l.Key, all > *st.Capacity, now); err != nil {
				return admission{}, err
			}
			if all > *st.Capacity {
				oc.oversubscribed++
				s.log.Warn("a link holds more than its reported capacity", "agent", agent, "held_bps", all, "capacity_bps", *st.Capacity)
			}
		}
		states = append(states, st)
	}

	a := admission{plan: PlanAdmission(setup, states)}
	for _, sf := range a.plan.Shortfalls {
		oc.refusalReasons = append(oc.refusalReasons, sf.Reason)
	}
	if len(a.plan.Victims) == 0 {
		return a, nil
	}
	if a.victims, err = loadVictims(ctx, tx, a.plan.Victims); err != nil {
		return admission{}, err
	}
	for _, v := range a.victims {
		a.expand = append(a.expand, missingKeys(v.links, rows)...)
	}
	return a, nil
}

// preempt releases each victim in full, on all its links, and records each
// preemption in reservation_events in the same transaction, so a preemption is
// never lost before the stream that tells its holder has heard of it. setup is
// the setup priority of the reservation that preempts; nil when none does (a
// lasting capacity cut). The events are added to oc.events, for the caller to
// publish after the commit.
func (s *Service) preempt(ctx context.Context, tx pgx.Tx, vs []victim, setup *uint8, agent string, now time.Time, oc *outcome) error {
	if len(vs) == 0 {
		return nil
	}
	ids := make([]int64, len(vs))
	for i, v := range vs {
		ids[i] = v.id
		ev := event{owner: v.owner, preempting: setup, links: v.links, reason: commonpb.Reason_REASON_PREEMPTED}
		if err := ev.record(ctx, tx, agent, now); err != nil {
			return err
		}
		oc.events = append(oc.events, ev)
		s.log.Info("reservation preempted", "agent", agent, "owner", v.owner.String(), "preempting_priority", priorityString(setup), "links", len(v.links))
	}
	if _, err := tx.Exec(ctx, `DELETE FROM reservations WHERE id = ANY($1)`, ids); err != nil {
		return fmt.Errorf("preempt: %w", err)
	}
	return nil
}

// priorityString names a preempting priority for the log.
func priorityString(p *uint8) string {
	if p == nil {
		return "none"
	}
	return fmt.Sprint(*p)
}

// finish counts a finished request and logs the change.
func (s *Service) finish(method, agent string, owner ownerKey, oc outcome) {
	s.metrics.record(oc)
	switch {
	case oc.admitted:
		s.log.Info("reservation changed", "method", method, "agent", agent, "owner", owner.String(), "preempted", oc.preemptions)
	default:
		s.log.Info("reservation refused", "method", method, "agent", agent, "owner", owner.String(), "reasons", strings.Join(oc.refusalReasons, ","))
	}
}

// bump increases a reservation's revision and records who changed it.
func bump(ctx context.Context, tx pgx.Tx, id int64, agent string, now time.Time) (uint64, error) {
	var rev int64
	err := tx.QueryRow(ctx, `UPDATE reservations SET revision = revision + 1, last_changed_by = $2, updated_at = $3 WHERE id = $1 RETURNING revision`, id, agent, now).Scan(&rev)
	if err != nil {
		return 0, fmt.Errorf("update the reservation: %w", err)
	}
	return uint64(rev), nil
}

func insertLinks(ctx context.Context, tx pgx.Tx, o ownerKey, links []linkReq) error {
	var id int64
	if err := tx.QueryRow(ctx, `SELECT id FROM reservations WHERE owner_kind = $1 AND owner_key = $2`, o.Kind, o.Key).Scan(&id); err != nil {
		return fmt.Errorf("read the new reservation: %w", err)
	}
	return insertLinksByID(ctx, tx, id, links)
}

func insertLinksByID(ctx context.Context, tx pgx.Tx, id int64, links []linkReq) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO reservation_links (reservation_id, link_key, bandwidth_bps)
		SELECT $1, k, b FROM unnest($2::text[], $3::bigint[]) AS v(k, b)`, id, linkKeys(links), amounts(links)); err != nil {
		return fmt.Errorf("insert the reservation's links: %w", err)
	}
	return nil
}

func linkKeys(links []linkReq) []string {
	out := make([]string, len(links))
	for i, l := range links {
		out[i] = l.Key
	}
	return out
}

func amounts(links []linkReq) []int64 {
	out := make([]int64, len(links))
	for i, l := range links {
		out[i] = int64(l.Bps)
	}
	return out
}

// missing lists the keys of held that have no locked row, so they are not
// locked yet.
func missing(held map[string]uint64, rows map[string]*linkRow) []string {
	var out []string
	for k := range held {
		if rows[k] == nil {
			out = append(out, k)
		}
	}
	return out
}

func missingKeys(keys []string, rows map[string]*linkRow) []string {
	var out []string
	for _, k := range keys {
		if rows[k] == nil {
			out = append(out, k)
		}
	}
	return out
}

// sameLinks reports whether the request names exactly the links held.
func sameLinks(held map[string]uint64, links []linkReq) bool {
	if len(held) != len(links) {
		return false
	}
	for _, l := range links {
		if _, ok := held[l.Key]; !ok {
			return false
		}
	}
	return true
}

func refusal(p Plan) *registrypb.Refusal {
	r := &registrypb.Refusal{}
	for _, s := range p.Shortfalls {
		r.Shortfalls = append(r.Shortfalls, &registrypb.LinkShortfall{LinkKey: s.Key, RequestedBps: s.Want, AvailableBps: s.Available})
	}
	return r
}

func reservationMsg(o ownerKey, links []linkReq, setup, hold uint8, end *time.Time, rev uint64, agent string) *registrypb.Reservation {
	ow, _ := o.owner() // o came from canonicalOwner, so it parses
	r := &registrypb.Reservation{
		Owner: ow, SetupPriority: uint32(setup), HoldPriority: uint32(hold), Revision: rev, LastChangedBy: agent,
	}
	for _, l := range links {
		r.Links = append(r.Links, &registrypb.LinkBandwidth{LinkKey: l.Key, BandwidthBps: l.Bps})
	}
	if end != nil {
		r.EndTime = timestamppb.New(*end)
	}
	return r
}

// setShortfall starts the capacity hold-down on a link whose reported capacity
// now falls below what is held, and cancels it for one that fits again. A
// shortfall that is already running keeps its start: the hold-down counts how
// long the capacity has stayed below, continuously.
func setShortfall(ctx context.Context, tx pgx.Tx, key string, short bool, now time.Time) error {
	var err error
	if short {
		_, err = tx.Exec(ctx, `UPDATE links SET oversubscribed_since = coalesce(oversubscribed_since, $2) WHERE link_key = $1`, key, now)
	} else {
		_, err = tx.Exec(ctx, `UPDATE links SET oversubscribed_since = NULL WHERE link_key = $1 AND oversubscribed_since IS NOT NULL`, key)
	}
	if err != nil {
		return fmt.Errorf("record the capacity shortfall: %w", err)
	}
	return nil
}
