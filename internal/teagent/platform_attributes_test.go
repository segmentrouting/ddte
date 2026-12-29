// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
)

type fakeOperator struct {
	operatorpb.UnimplementedAttributeServiceServer
	mu   sync.Mutex
	defs []*operatorpb.AttributeDefinition
	fail bool
}

func (f *fakeOperator) set(d []*operatorpb.AttributeDefinition, fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.defs, f.fail = d, fail
}

func (f *fakeOperator) ListAttributes(context.Context, *operatorpb.ListAttributesRequest) (*operatorpb.ListAttributesResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return nil, status.Error(codes.Unavailable, "down")
	}
	return &operatorpb.ListAttributesResponse{Definitions: f.defs}, nil
}

func attr(name string) *operatorpb.AttributeDefinition {
	return &operatorpb.AttributeDefinition{
		Name: name, Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING,
		AppliesTo:       []operatorpb.ElementKind{operatorpb.ElementKind_ELEMENT_KIND_LINK},
		FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_CLOSED,
	}
}

func TestAttributeSync(t *testing.T) {
	op := &fakeOperator{}
	conn := serve(t, func(s *grpc.Server) { operatorpb.RegisterAttributeServiceServer(s, op) })
	var applied int
	var applyErr error
	var last []*operatorpb.AttributeDefinition
	a := &AttributeSync{
		Client: operatorpb.NewAttributeServiceClient(conn), Log: quiet,
		Apply: func(d []*operatorpb.AttributeDefinition) error {
			applied++
			last = d
			return applyErr
		},
	}
	select {
	case <-a.Ready():
		t.Fatal("ready before any sync")
	default:
	}
	op.set([]*operatorpb.AttributeDefinition{attr("country_codes")}, false)
	a.SyncOnce(t.Context())
	<-a.Ready()
	if applied != 1 {
		t.Fatalf("applied %d times", applied)
	}
	a.SyncOnce(t.Context())
	if applied != 1 {
		t.Errorf("unchanged attributes were applied again (%d)", applied)
	}
	op.set([]*operatorpb.AttributeDefinition{attr("country_codes"), attr("zone")}, false)
	a.SyncOnce(t.Context())
	if applied != 2 || len(last) != 2 {
		t.Errorf("changed attributes: applied %d, %d definitions", applied, len(last))
	}
	// A platform that cannot be read leaves the last attributes in place.
	op.set(nil, true)
	a.SyncOnce(t.Context())
	if applied != 2 {
		t.Errorf("a failed read applied attributes (%d)", applied)
	}
	// Attributes the agent only partly accepts still count as applied.
	op.set([]*operatorpb.AttributeDefinition{attr("other")}, false)
	applyErr = errors.New("a template does not compile")
	a.SyncOnce(t.Context())
	a.SyncOnce(t.Context())
	if applied != 3 {
		t.Errorf("partly applied attributes were retried each poll (%d)", applied)
	}
}

func TestAttributeSyncRunStops(t *testing.T) {
	op := &fakeOperator{}
	conn := serve(t, func(s *grpc.Server) { operatorpb.RegisterAttributeServiceServer(s, op) })
	a := &AttributeSync{
		Client: operatorpb.NewAttributeServiceClient(conn), Interval: time.Hour, Log: quiet,
		Apply: func([]*operatorpb.AttributeDefinition) error { return nil },
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	<-a.Ready()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Run returned %v", err)
	}
}

func attrsForTest() []*operatorpb.AttributeDefinition {
	return []*operatorpb.AttributeDefinition{attr("country_codes")}
}
