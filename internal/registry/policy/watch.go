// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package policy

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/caller"
)

// hub wakes every WatchPolicy stream when the policy changes. It holds no
// queue and no per-watcher state, so a reload never waits on a watcher: each
// stream reads the current policy when it wakes.
type hub struct {
	mu     sync.Mutex
	wake   chan struct{}
	closed bool
	done   chan struct{}
}

func newHub() *hub { return &hub{wake: make(chan struct{}), done: make(chan struct{})} }

func (h *hub) changed() {
	h.mu.Lock()
	defer h.mu.Unlock()
	close(h.wake)
	h.wake = make(chan struct{})
}

func (h *hub) next() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.wake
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

// WatchPolicy streams the policy: the whole policy first, then the whole
// policy again after every change, each with a higher version. A watcher that
// cannot take a message within the send timeout is dropped with
// RESOURCE_EXHAUSTED and reconnects for the whole policy; a slow watcher never
// holds up a reload or another watcher. The role check (agent) is made by the
// registry's interceptor before this runs.
func (s *Service) WatchPolicy(_ *registrypb.WatchPolicyRequest, stream registrypb.PolicyService_WatchPolicyServer) error {
	if s.hub.isClosed() {
		return caller.Failure(codes.Unavailable, commonpb.Reason_REASON_UNSPECIFIED, "the registry is shutting down")
	}
	ctx := stream.Context()
	s.metrics.watchers.Add(1)
	defer s.metrics.watchers.Add(-1)
	var sent uint64
	for {
		// The wake channel is read before the policy: a reload in between
		// only makes the next message repeat it.
		wake := s.hub.next()
		h := s.cur.Load()
		if h.pol.Version() > sent {
			if err := sendWithin(ctx, s.opts.SendTimeout, func() error {
				return stream.Send(&registrypb.WatchPolicyResponse{Policy: h.msg})
			}); err != nil {
				return err
			}
			sent = h.pol.Version()
			s.metrics.sent.Add(1)
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-s.hub.done:
			return nil
		}
	}
}

// sendWithin runs send and gives up after d. A send that is still blocked
// when the handler returns is released by the stream ending.
func sendWithin(ctx context.Context, d time.Duration, send func() error) error {
	errc := make(chan error, 1)
	go func() { errc <- send() }()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case err := <-errc:
		return err
	case <-t.C:
		return caller.Failure(codes.ResourceExhausted, commonpb.Reason_REASON_UNSPECIFIED, "the watcher could not keep up; reconnect for the whole policy")
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	}
}

type counters struct {
	loads, rejected, sent atomic.Uint64
	version               atomic.Uint64
	watchers              atomic.Int64
}

// Snapshot is a copy of the counters. Names are provisional until the
// OpenTelemetry change (roadmap 13).
type Snapshot struct {
	// Version is the policy version being served.
	Version uint64
	// Loads counts policies put into service, the first included.
	Loads uint64
	// Rejected counts changed files that were refused.
	Rejected uint64
	// Watchers is the number of open WatchPolicy streams.
	Watchers int64
	// MessagesSent counts policies sent to watchers.
	MessagesSent uint64
}

// Snapshot returns the counters.
func (s *Service) Snapshot() Snapshot {
	return Snapshot{Version: s.metrics.version.Load(), Loads: s.metrics.loads.Load(), Rejected: s.metrics.rejected.Load(),
		Watchers: s.metrics.watchers.Load(), MessagesSent: s.metrics.sent.Load()}
}
