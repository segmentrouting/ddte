// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
)

// linkState is one link as WatchAvailable reports it. It is comparable, so the
// emitter sends a link only when its state differs from the last it sent.
type linkState struct {
	key      string
	capacity uint64
	avail    [8]uint64
}

func (l linkState) proto() *registrypb.LinkAvailability {
	a := make([]uint64, len(l.avail))
	copy(a, l.avail[:])
	return &registrypb.LinkAvailability{LinkKey: l.key, CapacityBps: l.capacity, AvailableBps: a}
}

const (
	readAllLinks = `
		SELECT l.link_key, l.capacity_bps, r.hold_priority, rl.bandwidth_bps
		FROM links l
		LEFT JOIN reservation_links rl ON rl.link_key = l.link_key
		LEFT JOIN reservations r ON r.id = rl.reservation_id
		WHERE l.capacity_bps IS NOT NULL
		ORDER BY l.link_key`
	readSomeLinks = `
		SELECT l.link_key, l.capacity_bps, r.hold_priority, rl.bandwidth_bps
		FROM links l
		LEFT JOIN reservation_links rl ON rl.link_key = l.link_key
		LEFT JOIN reservations r ON r.id = rl.reservation_id
		WHERE l.capacity_bps IS NOT NULL AND l.link_key = ANY($1)
		ORDER BY l.link_key`
)

// readStates reads the current capacity and availability of keys, or of every
// link if keys is nil. A link no agent has reported a capacity for is left
// out: its availability is not known, which is neither zero nor unlimited. One
// statement reads both capacity and holdings, so each link's values are
// consistent with each other.
func readStates(ctx context.Context, q queryer, keys []string) ([]linkState, error) {
	var rs pgx.Rows
	var err error
	if keys == nil {
		rs, err = q.Query(ctx, readAllLinks)
	} else {
		rs, err = q.Query(ctx, readSomeLinks, keys)
	}
	if err != nil {
		return nil, fmt.Errorf("read link availability: %w", err)
	}
	defer rs.Close()
	var out []linkState
	var held []Held
	var cur *linkState
	flush := func() {
		if cur != nil {
			cur.avail = AvailableByPriority(cur.capacity, held)
			out = append(out, *cur)
		}
		cur, held = nil, held[:0]
	}
	for rs.Next() {
		var key string
		var capacity int64
		var hold *int16
		var bps *int64
		if err := rs.Scan(&key, &capacity, &hold, &bps); err != nil {
			return nil, fmt.Errorf("read link availability: %w", err)
		}
		if cur == nil || cur.key != key {
			flush()
			cur = &linkState{key: key, capacity: uint64(capacity)}
		}
		if hold != nil && bps != nil {
			held = append(held, Held{Hold: uint8(*hold), Bps: uint64(*bps)})
		}
	}
	if err := rs.Err(); err != nil {
		return nil, fmt.Errorf("read link availability: %w", err)
	}
	flush()
	return out, nil
}

// hub is the notifier and the emitter of WatchAvailable. Requests tell it
// which links they changed, after their transaction committed. One goroutine,
// the emitter, then re-reads those links' current state from the database,
// compares it with what it last sent, assigns a version and hands the
// changes to every watcher. Reading after the commit, and sending whole
// current values, not deltas, makes the order in which transactions on
// different links commit irrelevant: every message is the latest state at
// the time it was read.
type hub struct {
	s          *Service
	maxPending int

	mu       sync.Mutex
	dirty    map[string]struct{}
	watchers map[*watcher]struct{}

	wake  chan struct{}
	reg   chan *registration
	syncs chan chan struct{}
	// done is closed when the emitter stops, which ends every watcher cleanly.
	done chan struct{}

	// Used by the emitter goroutine only.
	cur     map[string]linkState
	version uint64
}

type registration struct {
	resp chan registered
}

type registered struct {
	w   *watcher
	err error
}

func newHub(s *Service, maxPending int) *hub {
	return &hub{
		s: s, maxPending: maxPending,
		dirty:    map[string]struct{}{},
		watchers: map[*watcher]struct{}{},
		wake:     make(chan struct{}, 1),
		reg:      make(chan *registration),
		syncs:    make(chan chan struct{}),
		done:     make(chan struct{}),
		cur:      map[string]linkState{},
	}
}

// touched records that a committed transaction may have changed keys. It never
// blocks and never touches the database.
func (h *hub) touched(keys []string) {
	if len(keys) == 0 {
		return
	}
	h.mu.Lock()
	for _, k := range keys {
		h.dirty[k] = struct{}{}
	}
	h.mu.Unlock()
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// retryDelay is how long the emitter waits before reading again after a
// database error.
const retryDelay = time.Second

// run is the emitter. It returns when ctx ends, after ending every watcher.
func (h *hub) run(ctx context.Context) {
	defer close(h.done)
	// What the watchers that exist from here on are measured against: the state
	// now, so a link a request touched without changing is not sent again.
	if states, err := readStates(ctx, h.s.pool, nil); err == nil {
		for _, st := range states {
			h.cur[st.key] = st
		}
	} else if ctx.Err() == nil {
		h.s.log.Warn("could not read the links at start; sending every touched link once", "error", err)
	}
	var retry <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case r := <-h.reg:
			h.register(ctx, r)
		case ack := <-h.syncs:
			_ = h.flush(ctx) // a failure is logged and the links stay dirty
			close(ack)
		case <-h.wake:
			retry = h.flushOrRetry(ctx)
		case <-retry:
			retry = h.flushOrRetry(ctx)
		}
	}
}

func (h *hub) flushOrRetry(ctx context.Context) <-chan time.Time {
	if err := h.flush(ctx); err != nil && ctx.Err() == nil {
		return time.After(retryDelay)
	}
	return nil
}

// sync returns once the emitter has processed every touched call made before
// it. Tests use it to know the watchers have been handed the final state.
func (h *hub) sync(ctx context.Context) error {
	ack := make(chan struct{})
	select {
	case h.syncs <- ack:
	case <-ctx.Done():
		return ctx.Err()
	case <-h.done:
		return nil
	}
	select {
	case <-ack:
	case <-ctx.Done():
		return ctx.Err()
	case <-h.done:
	}
	return nil
}

// flush re-reads the dirty links and hands what changed to the watchers.
func (h *hub) flush(ctx context.Context) error {
	h.mu.Lock()
	keys := make([]string, 0, len(h.dirty))
	for k := range h.dirty {
		keys = append(keys, k)
	}
	h.dirty = map[string]struct{}{}
	h.mu.Unlock()
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	states, err := readStates(ctx, h.s.pool, keys)
	if err != nil {
		h.mu.Lock() // put them back; the next flush reads them
		for _, k := range keys {
			h.dirty[k] = struct{}{}
		}
		h.mu.Unlock()
		h.s.log.Warn("could not read the links to send to watchers; will retry", "error", err)
		return err
	}
	var changed []*registrypb.LinkAvailability
	for _, st := range states {
		if prev, ok := h.cur[st.key]; ok && prev == st {
			continue
		}
		h.cur[st.key] = st
		changed = append(changed, st.proto())
	}
	if len(changed) == 0 {
		return nil
	}
	h.version++
	for _, w := range h.snapshotWatchers() {
		if !w.offer(h.version, changed) {
			h.s.metrics.watcherDropped()
			h.s.log.Warn("a watcher fell behind and was dropped; it reconnects for a fresh snapshot")
		}
	}
	return nil
}

func (h *hub) snapshotWatchers() []*watcher {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*watcher, 0, len(h.watchers))
	for w := range h.watchers {
		out = append(out, w)
	}
	return out
}

// register reads every link for a new watcher's snapshot. It runs in the
// emitter, so the snapshot is ordered with the changes after it. The snapshot
// is not written into the emitter's own state: a change another watcher has
// not been sent yet must still be sent to it.
func (h *hub) register(ctx context.Context, r *registration) {
	states, err := readStates(ctx, h.s.pool, nil)
	if err != nil {
		r.resp <- registered{err: fmt.Errorf("read the links for a snapshot: %w", err)}
		return
	}
	links := make([]*registrypb.LinkAvailability, len(states))
	for i, st := range states {
		links[i] = st.proto()
	}
	h.version++
	w := &watcher{
		max:     h.maxPending,
		wake:    make(chan struct{}, 1),
		pending: map[string]*registrypb.LinkAvailability{},
		initial: &registrypb.WatchAvailableResponse{Version: h.version, Snapshot: true, Links: links},
	}
	h.mu.Lock()
	h.watchers[w] = struct{}{}
	h.mu.Unlock()
	r.resp <- registered{w: w}
}

// subscribe adds a watcher. It needs the emitter to be running.
func (h *hub) subscribe(ctx context.Context) (*watcher, error) {
	r := &registration{resp: make(chan registered, 1)}
	select {
	case h.reg <- r:
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	case <-h.done:
		return nil, unavailable("the registry is shutting down")
	}
	select {
	case res := <-r.resp:
		return res.w, res.err
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	case <-h.done:
		return nil, unavailable("the registry is shutting down")
	}
}

func (h *hub) leave(w *watcher) {
	h.mu.Lock()
	delete(h.watchers, w)
	h.mu.Unlock()
}

// watcher is one WatchAvailable stream. The emitter writes to it without ever
// waiting for the stream: it keeps the latest state of each changed link, so
// repeated changes to one link collapse to the last, and a watcher that is
// behind by more than max distinct links is dropped.
type watcher struct {
	max  int
	wake chan struct{}

	mu      sync.Mutex
	initial *registrypb.WatchAvailableResponse
	pending map[string]*registrypb.LinkAvailability
	version uint64
	dropped bool
}

// offer merges changed links into the watcher's pending state. It reports
// false, and marks the watcher dropped, if too many distinct links are
// waiting.
func (w *watcher) offer(version uint64, links []*registrypb.LinkAvailability) bool {
	w.mu.Lock()
	if w.dropped {
		// Already dropped and counted; its handler is ending.
		w.mu.Unlock()
		return true
	}
	for _, l := range links {
		w.pending[l.GetLinkKey()] = l
	}
	w.version = version
	if len(w.pending) > w.max {
		w.dropped = true
		w.pending, w.initial = nil, nil
		w.mu.Unlock()
		w.signal()
		return false
	}
	w.mu.Unlock()
	w.signal()
	return true
}

func (w *watcher) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// take returns the next message to send, nil if there is none yet, and whether
// the watcher was dropped. The first message is the snapshot; after it, one
// message carries every link that changed since the last, at its latest value.
func (w *watcher) take() (msg *registrypb.WatchAvailableResponse, dropped bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dropped {
		return nil, true
	}
	if w.initial != nil {
		msg, w.initial = w.initial, nil
		return msg, false
	}
	if len(w.pending) == 0 {
		return nil, false
	}
	links := make([]*registrypb.LinkAvailability, 0, len(w.pending))
	for _, l := range w.pending {
		links = append(links, l)
	}
	sort.Slice(links, func(i, j int) bool { return links[i].GetLinkKey() < links[j].GetLinkKey() })
	w.pending = map[string]*registrypb.LinkAvailability{}
	return &registrypb.WatchAvailableResponse{Version: w.version, Links: links}, false
}

// WatchAvailable streams the bandwidth available per link and setup priority:
// a snapshot of every link first, then the links that change, each with its
// current values.
//
// Versions increase within one registry process, in the order the registry
// sends them. They carry no meaning across a reconnect or a restart: a
// snapshot replaces everything the watcher knows, whatever its version.
func (s *Service) WatchAvailable(_ *registrypb.WatchAvailableRequest, stream registrypb.BandwidthService_WatchAvailableServer) error {
	ctx := stream.Context()
	w, err := s.hub.subscribe(ctx)
	if err != nil {
		return err
	}
	s.metrics.watcherJoined()
	defer func() {
		s.hub.leave(w)
		s.metrics.watcherLeft()
	}()
	if err := stream.SendHeader(nil); err != nil { // the subscription is live; see WatchPreemptions
		return err
	}
	for {
		msg, dropped := w.take()
		if dropped {
			return failure(codes.ResourceExhausted, commonpb.Reason_REASON_RESOURCE_EXHAUSTED,
				"the stream fell behind and was closed; reconnect for a fresh snapshot")
		}
		if msg != nil {
			if err := stream.Send(msg); err != nil {
				return err
			}
			s.metrics.messageSent()
			continue
		}
		select {
		case <-w.wake:
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-s.hub.done:
			return nil
		}
	}
}
