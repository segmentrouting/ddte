// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology"
	"github.com/segmentrouting/ddte/internal/topology/store"
)

// Store is what the service needs from the graph store. *store.Store
// implements it; tests use a fake.
type Store interface {
	Apply(ctx context.Context, changes []topology.Change) ([]*topologypb.TopologyChange, error)
	SetValues(ctx context.Context, as []store.Assignment) (applied, pending uint32, changes []*topologypb.TopologyChange, err error)
	Snapshot(ctx context.Context, layers []topologypb.Layer, chunkSize int, fn func(sequence uint64, elements []*topologypb.Element, last bool) error) error
	Changes(ctx context.Context, first uint64, layers []topologypb.Layer, limit int) ([]*topologypb.TopologyChange, uint64, error)
	Unpublished(ctx context.Context, limit int) ([]*topologypb.TopologyChange, error)
	MarkPublished(ctx context.Context, seq uint64) error
	Prune(ctx context.Context, cutoff time.Time) (int64, error)
}

var _ Store = (*store.Store)(nil)

// Options tune the service. Zero values take the defaults.
type Options struct {
	// SnapshotChunk is the most elements in one GetSnapshot message.
	SnapshotChunk int
	// WatchBatch is the most changes in one WatchChanges message.
	WatchBatch int
	// PollInterval is how often a change stream re-reads when no write wakes
	// it. Writes in this process wake it at once; the poll is the safety net.
	PollInterval time.Duration
}

func (o Options) withDefaults() Options {
	if o.SnapshotChunk <= 0 {
		o.SnapshotChunk = 500
	}
	if o.WatchBatch <= 0 {
		o.WatchBatch = 200
	}
	if o.PollInterval <= 0 {
		o.PollInterval = 2 * time.Second
	}
	return o
}

// Service implements topologypb.TopologyServiceServer over the graph store.
// Writes go through it (Apply, SetValues) so waiting streams are woken.
type Service struct {
	topologypb.UnimplementedTopologyServiceServer
	store  Store
	notify *Notifier
	opts   Options
	log    *slog.Logger
}

// New returns a Service.
func New(st Store, log *slog.Logger, opts Options) *Service {
	return &Service{store: st, notify: NewNotifier(), opts: opts.withDefaults(), log: log}
}

// Notifier lets other parts of the process (the bus publisher) wait for writes.
func (s *Service) Notifier() *Notifier { return s.notify }

// Apply writes adapter changes and wakes the change streams. It satisfies the
// ingest sink.
func (s *Service) Apply(ctx context.Context, changes []topology.Change) ([]*topologypb.TopologyChange, error) {
	out, err := s.store.Apply(ctx, changes)
	if len(out) > 0 {
		s.notify.Notify()
	}
	return out, err
}

// SetValues stores operator attribute values and wakes the change streams.
func (s *Service) SetValues(ctx context.Context, as []store.Assignment) (applied, pending uint32, err error) {
	applied, pending, changes, err := s.store.SetValues(ctx, as)
	if len(changes) > 0 {
		s.notify.Notify()
	}
	return applied, pending, err
}

func validateLayers(layers []topologypb.Layer) error {
	for _, l := range layers {
		if l == topologypb.Layer_LAYER_UNSPECIFIED || topologypb.Layer_name[int32(l)] == "" {
			return status.Errorf(codes.InvalidArgument, "layer %d is not a known layer", int32(l))
		}
	}
	return nil
}

// GetSnapshot streams the current state in chunks, the last marked last.
func (s *Service) GetSnapshot(req *topologypb.GetSnapshotRequest, stream topologypb.TopologyService_GetSnapshotServer) error {
	if err := validateLayers(req.GetLayers()); err != nil {
		return err
	}
	err := s.store.Snapshot(stream.Context(), req.GetLayers(), s.opts.SnapshotChunk, func(seq uint64, els []*topologypb.Element, last bool) error {
		return stream.Send(&topologypb.GetSnapshotResponse{Sequence: seq, Elements: els, Last: last})
	})
	return s.mapErr(stream.Context(), err, "snapshot")
}

// WatchChanges streams changes from from_sequence (inclusive) and keeps going
// until the client leaves. It blocks when it has caught up and is woken by the
// next write.
func (s *Service) WatchChanges(req *topologypb.WatchChangesRequest, stream topologypb.TopologyService_WatchChangesServer) error {
	if err := validateLayers(req.GetLayers()); err != nil {
		return err
	}
	ctx := stream.Context()
	first := req.GetFromSequence()
	poll := time.NewTimer(s.opts.PollInterval)
	defer poll.Stop()
	for {
		// Take the wake-up channel before reading, so a write between the read
		// and the wait is not missed.
		wake := s.notify.Wait()
		changes, next, err := s.store.Changes(ctx, first, req.GetLayers(), s.opts.WatchBatch)
		if err != nil {
			return s.mapErr(ctx, err, "changes")
		}
		if len(changes) > 0 {
			if err := stream.Send(&topologypb.WatchChangesResponse{Changes: changes}); err != nil {
				return err
			}
		}
		full := len(changes) == s.opts.WatchBatch // more may be waiting
		first = next
		if full {
			continue
		}
		if !poll.Stop() {
			select {
			case <-poll.C:
			default:
			}
		}
		poll.Reset(s.opts.PollInterval)
		select {
		case <-wake:
		case <-poll.C:
		case <-ctx.Done():
			return nil
		}
	}
}

// mapErr turns store errors into gRPC statuses. A sequence the store cannot
// serve is OUT_OF_RANGE, which tells the consumer to take a new snapshot.
// Anything else is Internal without detail: the cause is logged here, not sent.
func (s *Service) mapErr(ctx context.Context, err error, what string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrTooOld), errors.Is(err, store.ErrAhead):
		return status.Error(codes.OutOfRange, err.Error())
	case ctx.Err() != nil:
		return status.FromContextError(ctx.Err()).Err()
	}
	s.log.Error("topology store error", "operation", what, "error", err)
	return status.Error(codes.Internal, fmt.Sprintf("%s failed", what))
}

// RunRetention removes change-log entries older than window every interval,
// until ctx ends. now is injected so tests need no wall clock.
func (s *Service) RunRetention(ctx context.Context, window, interval time.Duration, now func() time.Time) error {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			n, err := s.store.Prune(ctx, now().Add(-window))
			if err != nil && ctx.Err() == nil {
				return fmt.Errorf("prune change log: %w", err)
			}
			if n > 0 {
				s.log.Info("pruned change log", "removed", n)
			}
		}
	}
}
