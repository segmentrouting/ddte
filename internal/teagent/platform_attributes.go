// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

// This file and platform_feed.go are the TE agent's whole use of the
// platform's API, kept together so the boundary stays visible: the topology
// feed (platform_feed.go) and the operator attribute registry (here). The
// agent works with neither attribute registry nor templates from the
// platform: templates and colors come from ddte-registry (templates.go).

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
)

// AttributeSync copies the platform's operator attribute registry into the
// agent, so templates that name an attribute can be compiled. The operator API
// has no watch, so it polls; a change is applied only when the list differs
// from what was last applied. It runs only when the agent is configured to read
// the platform's attributes.
type AttributeSync struct {
	Client operatorpb.AttributeServiceClient
	// Interval is the poll period (default 30 s).
	Interval time.Duration
	// Apply installs the definitions; Service.SetAttributes has this shape. Its
	// error (a template that no longer compiles) is logged, and the rest apply.
	Apply func([]*operatorpb.AttributeDefinition) error
	Log   *slog.Logger

	once  sync.Once
	ready chan struct{}

	last []*operatorpb.AttributeDefinition
	have bool
}

// Ready is closed once the attributes have been applied.
func (a *AttributeSync) Ready() <-chan struct{} {
	a.once.Do(func() { a.ready = make(chan struct{}) })
	return a.ready
}

// Run polls until ctx ends.
func (a *AttributeSync) Run(ctx context.Context) error {
	iv := a.Interval
	if iv <= 0 {
		iv = 30 * time.Second
	}
	t := time.NewTicker(iv)
	defer t.Stop()
	for {
		a.SyncOnce(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

// SyncOnce reads the attribute registry and applies it if it changed. On a
// read failure the agent keeps what it has.
func (a *AttributeSync) SyncOnce(ctx context.Context) {
	log := a.Log
	if log == nil {
		log = slog.Default()
	}
	defs, err := a.Client.ListAttributes(ctx, &operatorpb.ListAttributesRequest{})
	if err != nil {
		log.Warn("reading the platform's attribute registry failed; keeping the last one", "error", err)
		return
	}
	d := defs.GetDefinitions()
	if a.have && slices.EqualFunc(d, a.last, func(x, y *operatorpb.AttributeDefinition) bool { return proto.Equal(x, y) }) {
		return
	}
	if err := a.Apply(d); err != nil {
		log.Warn("some templates do not compile against the platform's attributes", "error", err)
	}
	a.last, a.have = d, true
	select {
	case <-a.Ready():
	default:
		close(a.ready)
	}
}
