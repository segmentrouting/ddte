// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	"github.com/segmentrouting/ddte/pkg/compute"
	"github.com/segmentrouting/ddte/pkg/encoders"
	"github.com/segmentrouting/ddte/pkg/graph"
)

// classKey names a path class: endpoints with the same key get the same
// computation. Only what changes the computed path or its carriers is in it.
type classKey struct {
	From, To       string // router keys
	IntentTemplate string
	Exact          encoders.Exactness
	Caps           string
}

// capsKey is the part of an endpoint's capabilities that changes the
// computation: the SRH depth, the uSID modes and the uSID format. Encapsulation
// flavors only change how the result is written down.
func capsKey(c *commonpb.Capabilities) string {
	modes := make([]int, 0, len(c.GetUsidModes()))
	for _, m := range c.GetUsidModes() {
		modes = append(modes, int(m))
	}
	slices.Sort(modes)
	modes = slices.Compact(modes)
	f := c.GetUsidFormat()
	return fmt.Sprintf("%d/%v/%d.%d.%d.%d", c.GetMaxSidDepth(), modes,
		f.GetLocatorBlockLength(), f.GetLocatorNodeLength(), f.GetFunctionLength(), f.GetArgumentLength())
}

// classResult is a computed class, including a failure: that is as true as a
// path until the topology changes.
type classResult struct {
	Result compute.Result
	Err    error
	// Sequence is the graph sequence the answer was computed at.
	Sequence uint64
	At       time.Time
	// Basis is what a successful result depends on; BasisOK is false when it
	// could not be listed, and the result then depends on everything.
	Basis   basis
	BasisOK bool
}

// classCache holds computed path classes. An entry serves a request only if
// the graph has not moved and it is younger than maxAge. The graph's sequence
// is a coarse test, deliberately: the change-driven index that keeps entries
// across unrelated changes comes with the change push (WP6c). The cache lives
// inside the registry state, so a new intent template or attribute set starts empty.
type classCache struct {
	mu     sync.Mutex
	m      map[classKey]classResult
	max    int
	maxAge time.Duration
}

func newClassCache(limit int, maxAge time.Duration) *classCache {
	return &classCache{m: map[classKey]classResult{}, max: limit, maxAge: maxAge}
}

// get returns the entry for k if it is still valid at sequence seq and time now.
func (c *classCache) get(k classKey, seq uint64, now time.Time) (classResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]
	if !ok || e.Sequence != seq || now.Sub(e.At) >= c.maxAge || now.Before(e.At) {
		return classResult{}, false
	}
	return e, true
}

func (c *classCache) put(k classKey, e classResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= c.max {
		clear(c.m)
	}
	c.m[k] = e
}

// advance keeps what a batch of changes cannot have touched and drops the
// rest. An added or changed element can improve any path, so those drop every
// entry; a removal drops the entries whose basis holds the element. A failure
// is dropped on any change, because a removal can turn a capability failure
// into a path. Survivors are valid at the new sequence. Prefix changes do not
// matter here: a class is routers, not prefixes.
func (c *classCache) advance(d graph.Delta) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.m {
		keep := len(d.Added) == 0 && len(d.Modified) == 0 && e.Err == nil && e.BasisOK && !e.Basis.touches(d.Removed)
		if !keep {
			delete(c.m, k)
			continue
		}
		e.Sequence = d.Sequence
		c.m[k] = e
	}
}

// clear empties the cache.
func (c *classCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.m)
}

// size is the number of entries held.
func (c *classCache) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}

// freshKey marks a context whose path checks recompute from the graph.
type freshKey struct{}

// freshSet is the classes a fresh call has already recomputed: each is
// computed once and then served from the cache to the call's other paths, so a
// poll of a thousand paths of one class costs one computation.
type freshSet struct {
	mu   sync.Mutex
	done map[classKey]struct{}
}

// fresh returns ctx marked so that every class a check needs is computed from
// the graph instead of being served from the cache.
func fresh(ctx context.Context) context.Context {
	return context.WithValue(ctx, freshKey{}, &freshSet{done: map[classKey]struct{}{}})
}

func freshOf(ctx context.Context) *freshSet {
	f, _ := ctx.Value(freshKey{}).(*freshSet)
	return f
}

// skipCache reports whether the cache must be bypassed for k, and records that
// the class is then computed.
func (f *freshSet) skipCache(k classKey) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.done[k]; ok {
		return false
	}
	f.done[k] = struct{}{}
	return true
}
