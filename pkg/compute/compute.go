// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package compute ties the computation library together: an intent template
// and two endpoints go in, and an encoded path or a typed error comes out.
//
// It is what the TE agent calls for every request, so it takes no locks
// beyond the graph's read lock and does no I/O.
package compute

import (
	"context"
	"errors"
	"fmt"
	"time"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/pkg/constraints"
	"github.com/segmentrouting/ddte/pkg/encoders"
	"github.com/segmentrouting/ddte/pkg/graph"
	"github.com/segmentrouting/ddte/pkg/solvers"
)

// ErrNoPath means no path satisfies the request. It wraps solvers.ErrNoPath.
var ErrNoPath = solvers.ErrNoPath

// ErrInvalid means the request or intent template cannot be computed.
var ErrInvalid = errors.New("invalid request")

// IPv6 is the multi-topology the SRv6 computation uses.
const IPv6 = 2

// Engine computes paths over a graph.
type Engine struct {
	Graph  *graph.Graph
	Env    *constraints.Env
	Solver solvers.Solver
	// Now is the clock for judging attribute freshness.
	Now func() time.Time
}

// Prepared is an intent template compiled once and used for many requests.
type Prepared struct {
	intentTemplate *registrypb.IntentTemplate
	compiled       *constraints.Compiled
}

// Prepare compiles an intent template. Warnings are CheckIntentTemplate's.
func (e *Engine) Prepare(p *registrypb.IntentTemplate) (*Prepared, []string, error) {
	c, warnings, err := e.Env.Compile(p)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if p.GetFlexAlgo() != 0 && c.HasCost() {
		// A Flex-Algo's topology and metric are fixed by its definition; the
		// routers forward by them, so a path may not be costed differently.
		return nil, nil, fmt.Errorf("%w: an intent template with a flex_algo cannot set a cost expression", ErrInvalid)
	}
	return &Prepared{intentTemplate: p, compiled: c}, warnings, nil
}

// Request is one path to compute.
type Request struct {
	// Source and Destination are topology Node keys.
	Source, Destination string
	IntentTemplate      *Prepared
	// Exact says how exactly the routers must follow the path.
	Exact encoders.Exactness
	// Capabilities are the headend's declared capabilities.
	Capabilities *commonpb.Capabilities
}

// Result is a computed and encoded path.
type Result struct {
	Path     solvers.Path
	Encoding encoders.Result
	// Topology is the constrained topology the path was computed in; Native is
	// the algorithm's own, which the routers forward by.
	Topology, Native *graph.Topology
	// Alternatives are the other equal-cost paths, in rule 10 order.
	Alternatives []solvers.Path
	// Excluded counts what the intent template's expressions excluded for lack of data.
	Excluded *constraints.Stats
	// Sequence is the graph sequence the answer is consistent with.
	Sequence uint64
}

// Compute finds the best path and encodes it. The error is ErrNoPath, an
// *encoders.CapabilityError, or ErrInvalid.
func (e *Engine) Compute(ctx context.Context, req Request) (Result, error) {
	if req.IntentTemplate == nil {
		return Result{}, fmt.Errorf("%w: no intent template", ErrInvalid)
	}
	p := req.IntentTemplate.intentTemplate
	native, err := e.Graph.Topology(graph.Selector{MT: IPv6, Algorithm: p.GetFlexAlgo()})
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	gc, stats := req.IntentTemplate.compiled.Constraints(constraints.Options{Now: e.Now}, req.Source, req.Destination)
	top := native.Constrain(gc)

	src, ok1 := top.Index(req.Source)
	dst, ok2 := top.Index(req.Destination)
	if !ok1 || !ok2 {
		return Result{}, ErrNoPath
	}
	sreq := solvers.Request{Source: src, Destination: dst}
	for _, k := range p.GetWaypointNodeKeys() {
		i, ok := top.Index(k)
		if !ok {
			return Result{}, ErrNoPath
		}
		sreq.Via = append(sreq.Via, i)
	}
	paths, err := e.Solver.Solve(ctx, top, sreq)
	if err != nil {
		return Result{}, err
	}
	if len(paths[0].Hops) == 0 {
		// Source and destination are the same router: nothing to encode.
		return Result{Path: paths[0], Topology: top, Native: native, Excluded: stats, Sequence: top.Sequence}, nil
	}
	enc, err := encoders.EncodeUSID(encoders.Input{
		Native: native, Constrained: top, Path: paths[0],
		Algorithm: p.GetFlexAlgo(), Exact: req.Exact, Capabilities: req.Capabilities,
	})
	if err != nil {
		return Result{}, err
	}
	return Result{Path: paths[0], Encoding: enc, Topology: top, Native: native,
		Alternatives: paths[1:], Excluded: stats, Sequence: top.Sequence}, nil
}
