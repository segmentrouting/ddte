// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package wante

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/proto"

	operatorpb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/operator/v1alpha1"
)

// RegistrySync copies the operator's attribute registry and constraint
// profiles into the agent. The operator API has no watch, so it polls; a
// change is applied only when the lists differ from what was last applied.
// Everything behind Apply is one interface, so a watch can replace the poll.
type RegistrySync struct {
	Attributes operatorpb.AttributeServiceClient
	Profiles   operatorpb.ConstraintProfileServiceClient
	// Interval is the poll period (default 30 s).
	Interval time.Duration
	// Apply installs a registry; Service.SetRegistry has this shape. Its error
	// (a profile that does not compile) is logged, and the rest still apply.
	Apply func([]*operatorpb.AttributeDefinition, []*operatorpb.ConstraintProfile) error
	Log   *slog.Logger

	once  sync.Once
	ready chan struct{}

	lastDefs     []*operatorpb.AttributeDefinition
	lastProfiles []*operatorpb.ConstraintProfile
	have         bool
}

// Ready is closed once a registry has been applied.
func (r *RegistrySync) Ready() <-chan struct{} {
	r.once.Do(func() { r.ready = make(chan struct{}) })
	return r.ready
}

// Run polls until ctx ends.
func (r *RegistrySync) Run(ctx context.Context) error {
	iv := r.Interval
	if iv <= 0 {
		iv = 30 * time.Second
	}
	t := time.NewTicker(iv)
	defer t.Stop()
	for {
		r.SyncOnce(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

// SyncOnce reads the registry and applies it if it changed. On a read failure
// the agent keeps what it has.
func (r *RegistrySync) SyncOnce(ctx context.Context) {
	log := r.Log
	if log == nil {
		log = slog.Default()
	}
	defs, err := r.Attributes.ListAttributes(ctx, &operatorpb.ListAttributesRequest{})
	if err != nil {
		log.Warn("reading the attribute registry failed; keeping the last one", "error", err)
		return
	}
	profs, err := r.Profiles.ListConstraintProfiles(ctx, &operatorpb.ListConstraintProfilesRequest{})
	if err != nil {
		log.Warn("reading the constraint profiles failed; keeping the last ones", "error", err)
		return
	}
	d, p := defs.GetDefinitions(), profs.GetProfiles()
	if r.have && sameList(d, r.lastDefs) && sameList(p, r.lastProfiles) {
		return
	}
	if err := r.Apply(d, p); err != nil {
		log.Warn("some of the registry was not applied", "error", err)
	}
	r.lastDefs, r.lastProfiles, r.have = d, p, true
	select {
	case <-r.Ready():
	default:
		close(r.ready)
	}
}

func sameList[T proto.Message](a, b []T) bool {
	return slices.EqualFunc(a, b, func(x, y T) bool { return proto.Equal(x, y) })
}

// tokenCredentials sends a bearer token with every call. Dev mode only: the
// token travels in clear text unless the connection is secured, which is why
// RequireTransportSecurity says no and the agent's configuration says so in
// its startup warning.
type tokenCredentials struct{ token string }

func (t tokenCredentials) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + t.token}, nil
}

func (tokenCredentials) RequireTransportSecurity() bool { return false }

var _ credentials.PerRPCCredentials = tokenCredentials{}
