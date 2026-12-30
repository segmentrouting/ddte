// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package fake

import (
	"context"
	"sort"
	"sync"

	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/client"
)

type waker interface{ wakeUp() }

// sub is one open stream's queue. A stream that ended keeps what it had queued
// until read, then returns its error.
type sub[T any] struct {
	mu    sync.Mutex
	queue []*T
	err   error
	wake  chan struct{}
}

func newSub[T any]() *sub[T] { return &sub[T]{wake: make(chan struct{}, 1)} }

func (s *sub[T]) push(m *T) {
	s.mu.Lock()
	s.queue = append(s.queue, m)
	s.mu.Unlock()
	s.wakeUp()
}

func (s *sub[T]) end(err error) {
	s.mu.Lock()
	s.err = err
	s.mu.Unlock()
}

func (s *sub[T]) wakeUp() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// memStream is the client side of a sub.
type memStream[T any] struct {
	ctx context.Context
	s   *sub[T]
}

func (m memStream[T]) Live() error { return nil } // the subscription exists once open returns

func (m memStream[T]) Recv() (*T, error) {
	for {
		m.s.mu.Lock()
		if len(m.s.queue) > 0 {
			x := m.s.queue[0]
			m.s.queue = m.s.queue[1:]
			m.s.mu.Unlock()
			return x, nil
		}
		err := m.s.err
		m.s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		select {
		case <-m.s.wake:
		case <-m.ctx.Done():
			return nil, m.ctx.Err()
		}
	}
}

// snapshot is every link's availability. Caller holds r.mu.
func (r *Registry) availability(keys []string) []*registrypb.LinkAvailability {
	sort.Strings(keys)
	var out []*registrypb.LinkAvailability
	prev := ""
	for _, k := range keys {
		if k == prev {
			continue
		}
		prev = k
		ls := r.links[k]
		if ls == nil {
			continue
		}
		la := &registrypb.LinkAvailability{LinkKey: k, CapacityBps: ls.capacity}
		for p := 0; p <= maxPriority; p++ {
			la.AvailableBps = append(la.AvailableBps, r.availableAt(k, uint8(p), nil))
		}
		out = append(out, la)
	}
	return out
}

// notifyAvailable sends the current values of the touched links to every
// availability stream. Caller holds r.mu.
func (r *Registry) notifyAvailable(touched []string) {
	if len(touched) == 0 || len(r.avail) == 0 {
		return
	}
	links := r.availability(touched)
	if len(links) == 0 {
		return
	}
	r.version++
	for _, s := range r.avail {
		s.push(&registrypb.WatchAvailableResponse{Version: r.version, Links: links})
	}
}

// publish sends a preemption notice to every preemption stream.
func (r *Registry) publish(m *registrypb.WatchPreemptionsResponse) {
	for _, s := range r.pre {
		s.push(m)
	}
}

// WatchAvailable implements client.Registry.
func (a *Agent) WatchAvailable(ctx context.Context, onUpdate func(*registrypb.WatchAvailableResponse), onLive func(error)) error {
	r := a.r
	return client.Watch(ctx, r.opts, "available", func(ctx context.Context) (client.Stream[registrypb.WatchAvailableResponse], error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if err := r.begin("WatchAvailable"); err != nil {
			return nil, err
		}
		s := newSub[registrypb.WatchAvailableResponse]()
		var keys []string
		for k := range r.links {
			keys = append(keys, k)
		}
		r.version++
		s.push(&registrypb.WatchAvailableResponse{Version: r.version, Snapshot: true, Links: r.availability(keys)})
		r.avail = append(r.avail, s)
		return memStream[registrypb.WatchAvailableResponse]{ctx, s}, nil
	}, onUpdate, onLive)
}

// WatchPreemptions implements client.Registry.
func (a *Agent) WatchPreemptions(ctx context.Context, onNotice func(*registrypb.WatchPreemptionsResponse), onLive func(error)) error {
	r := a.r
	return client.Watch(ctx, r.opts, "preemptions", func(ctx context.Context) (client.Stream[registrypb.WatchPreemptionsResponse], error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if err := r.begin("WatchPreemptions"); err != nil {
			return nil, err
		}
		s := newSub[registrypb.WatchPreemptionsResponse]()
		r.pre = append(r.pre, s)
		return memStream[registrypb.WatchPreemptionsResponse]{ctx, s}, nil
	}, onNotice, onLive)
}
