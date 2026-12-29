// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package templates

import (
	"context"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/caller"
)

// hub tells WatchTemplates streams that something changed. A writer calls
// changed only after its statement committed, never before. The set is small,
// so a stream does not queue changes: it sends the whole set each time it
// wakes, and a slow stream simply skips the versions in between. It can
// neither delay a writer nor grow without bound.
type hub struct {
	mu      sync.Mutex
	version uint64
	wake    chan struct{}
	closed  bool
	done    chan struct{}
}

func newHub() *hub {
	return &hub{version: 1, wake: make(chan struct{}), done: make(chan struct{})}
}

// changed advances the version and wakes every stream.
func (h *hub) changed() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.version++
	close(h.wake)
	h.wake = make(chan struct{})
}

// state is the current version and a channel that closes at the next change.
func (h *hub) state() (uint64, <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.version, h.wake
}

func (h *hub) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed {
		h.closed = true
		close(h.done)
	}
}

func (h *hub) isClosed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

// readSet reads every template and color in one snapshot, so the two lists
// agree with each other.
func (s *Service) readSet(ctx context.Context) (*registrypb.WatchTemplatesResponse, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // read-only: nothing to lose
	ts, err := readTemplates(ctx, tx)
	if err != nil {
		return nil, err
	}
	cs, err := readColors(ctx, tx)
	if err != nil {
		return nil, err
	}
	return &registrypb.WatchTemplatesResponse{IntentTemplates: ts, Colors: cs}, nil
}

// WatchTemplates streams every template and color entry. The first message of
// every stream is the full set, and replaces whatever the watcher held; each
// later message is the full set again after a change, with a higher version.
// A version orders messages within one registry process; a watcher never
// compares versions across a reconnect or a restart.
func (s *Service) WatchTemplates(_ *registrypb.WatchTemplatesRequest, stream registrypb.IntentTemplateService_WatchTemplatesServer) error {
	if s.hub.isClosed() {
		return caller.Failure(codes.Unavailable, commonpb.Reason_REASON_UNSPECIFIED, "the registry is shutting down")
	}
	ctx := stream.Context()
	s.metrics.add(func(m *Snapshot) { m.Watchers++ })
	defer s.metrics.add(func(m *Snapshot) { m.Watchers-- })
	for {
		// The version is read before the set, so a set is never older than
		// its version; a change in between only means the next message repeats it.
		version, wake := s.hub.state()
		set, err := s.readSet(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return status.FromContextError(ctx.Err()).Err()
			}
			return err
		}
		set.Version = version
		if err := stream.Send(set); err != nil {
			return err
		}
		s.metrics.add(func(m *Snapshot) { m.MessagesSent++ })
		select {
		case <-wake:
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-s.hub.done:
			return nil
		}
	}
}
