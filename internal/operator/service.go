// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package operator

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/segmentrouting/ddte/internal/identity"
	"github.com/segmentrouting/ddte/pkg/constraints"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
)

// Assignment is one attribute value for one topology element.
type Assignment struct {
	ElementKey string
	Attribute  string
	Value      *commonpb.AttributeValue
}

// ValueSink stores validated attribute values. It reports how many landed on
// an element that exists (applied) and how many are held for one that does
// not (pending). The topology service is the real sink; the in-memory Store is
// the default and holds everything as pending, because it knows no elements.
type ValueSink interface {
	SetValues(ctx context.Context, as []Assignment) (applied, pending uint32, err error)
}

// Service implements AttributeService and ConstraintProfileService. Who may
// call it is decided by the identity interceptor, not here.
type Service struct {
	operatorpb.UnimplementedAttributeServiceServer
	operatorpb.UnimplementedConstraintProfileServiceServer

	store *Store
	sink  ValueSink
	log   *slog.Logger
	now   func() time.Time
	// env is rebuilt from the registry whenever an attribute is registered.
	env *constraints.Env
}

// NewService returns a Service over store. now is injected so tests need no
// wall clock. A nil sink keeps values in the Store, all pending.
func NewService(store *Store, log *slog.Logger, now func() time.Time, sink ValueSink) (*Service, error) {
	if sink == nil {
		sink = store
	}
	s := &Service{store: store, sink: sink, log: log, now: now}
	store.mu.RLock()
	defer store.mu.RUnlock()
	return s, s.rebuildEnvLocked()
}

// rebuildEnvLocked needs store.mu held.
func (s *Service) rebuildEnvLocked() error {
	defs := make([]*operatorpb.AttributeDefinition, 0, len(s.store.attrs))
	for _, k := range sortedKeys(s.store.attrs) {
		defs = append(defs, s.store.attrs[k])
	}
	env, err := constraints.NewEnv(defs)
	if err != nil {
		return fmt.Errorf("rebuild constraint environment: %w", err)
	}
	s.env = env
	return nil
}

// RegisterAttribute adds an attribute definition. Registering an identical
// definition again succeeds, so a client can retry; a different one under the
// same name is ALREADY_EXISTS, because profiles already compiled against the
// old type would change meaning.
func (s *Service) RegisterAttribute(_ context.Context, req *operatorpb.RegisterAttributeRequest) (*operatorpb.RegisterAttributeResponse, error) {
	d := req.GetDefinition()
	if err := validateDefinition(d); err != nil {
		return nil, err
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	if old, ok := s.store.attrs[d.GetName()]; ok {
		if proto.Equal(old, d) {
			return &operatorpb.RegisterAttributeResponse{Definition: old}, nil
		}
		return nil, status.Errorf(codes.AlreadyExists, "attribute %q is already registered with a different definition", d.GetName())
	}
	s.store.attrs[d.GetName()] = proto.Clone(d).(*operatorpb.AttributeDefinition)
	if err := s.rebuildEnvLocked(); err != nil {
		delete(s.store.attrs, d.GetName())
		return nil, status.Error(codes.Internal, "could not update the constraint environment")
	}
	s.log.Info("attribute registered", "attribute", d.GetName())
	return &operatorpb.RegisterAttributeResponse{Definition: d}, nil
}

// ListAttributes returns the registry ordered by name.
func (s *Service) ListAttributes(context.Context, *operatorpb.ListAttributesRequest) (*operatorpb.ListAttributesResponse, error) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	out := &operatorpb.ListAttributesResponse{}
	for _, k := range sortedKeys(s.store.attrs) {
		out.Definitions = append(out.Definitions, s.store.attrs[k])
	}
	return out, nil
}

// SetAttributeValues stores values for registered attributes. The batch is
// all or nothing. Element keys are not checked against the topology until the
// topology service exists (WP3), so every value is held and counted as
// pending, and applied is 0. WP3 moves a value to applied when its element
// appears.
func (s *Service) SetAttributeValues(ctx context.Context, req *operatorpb.SetAttributeValuesRequest) (*operatorpb.SetAttributeValuesResponse, error) {
	as := req.GetAssignments()
	if len(as) > maxAssignments {
		return nil, invalid("at most %d assignments per call", maxAssignments)
	}
	source := "operator"
	if c, ok := identity.CallerFromContext(ctx); ok {
		source = "operator:" + c.Principal.GetPrincipalId()
	}
	staged, err := s.validateAssignments(as, source)
	if err != nil {
		return nil, err
	}
	applied, pending, err := s.sink.SetValues(ctx, staged) // not under the registry lock: a sink may take its own
	if err != nil {
		s.log.Error("store attribute values", "error", err)
		return nil, status.Error(codes.Internal, "could not store the values")
	}
	return &operatorpb.SetAttributeValuesResponse{Applied: applied, Pending: pending}, nil
}

// validateAssignments checks every assignment against the registry and returns
// the ones to store, the last for an element and attribute winning. The
// registry is read-locked only while checking.
func (s *Service) validateAssignments(as []*operatorpb.AttributeAssignment, source string) ([]Assignment, error) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	staged := make([]Assignment, 0, len(as))
	seen := map[valueKey]int{}
	for i, a := range as {
		def, ok := s.store.attrs[a.GetAttribute()]
		if !ok {
			return nil, invalid("assignment %d: attribute %q is not registered", i, a.GetAttribute())
		}
		if err := validateAssignment(a, def); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "assignment %d: %s", i, status.Convert(err).Message())
		}
		asg := Assignment{ElementKey: a.GetElementKey(), Attribute: a.GetAttribute(), Value: s.withProvenance(a.GetValue(), def, source)}
		k := valueKey{a.GetElementKey(), a.GetAttribute()}
		if at, dup := seen[k]; dup {
			staged[at] = asg
			continue
		}
		seen[k] = len(staged)
		staged = append(staged, asg)
	}
	return staged, nil
}

// withProvenance fills what the operator left out: source, collection time
// and the attribute's default TTL.
func (s *Service) withProvenance(v *commonpb.AttributeValue, def *operatorpb.AttributeDefinition, source string) *commonpb.AttributeValue {
	out := proto.Clone(v).(*commonpb.AttributeValue)
	if out.Provenance == nil {
		out.Provenance = &commonpb.Provenance{}
	}
	p := out.Provenance
	if p.Source == "" {
		p.Source = source
	}
	if p.CollectedAt == nil {
		p.CollectedAt = timestamppb.New(s.now())
	}
	if p.Ttl == nil && def.GetDefaultTtl() != nil {
		p.Ttl = def.GetDefaultTtl()
	}
	if p.Confidence == 0 {
		p.Confidence = 1
	}
	return out
}

// CreateConstraintProfile type-checks the profile's CEL against the registry
// and stores it. Warnings are returned in the response and also logged.
func (s *Service) CreateConstraintProfile(_ context.Context, req *operatorpb.CreateConstraintProfileRequest) (*operatorpb.CreateConstraintProfileResponse, error) {
	p := req.GetProfile()
	if err := validateProfileShape(p); err != nil {
		return nil, err
	}
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	if _, ok := s.store.profiles[p.GetName()]; ok {
		return nil, status.Errorf(codes.AlreadyExists, "profile %q already exists", p.GetName())
	}
	warns, err := s.env.CheckProfile(p)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid expression: %v", err)
	}
	for _, w := range warns {
		s.log.Warn("constraint profile warning", "profile", p.GetName(), "warning", w)
	}
	s.store.profiles[p.GetName()] = proto.Clone(p).(*operatorpb.ConstraintProfile)
	s.log.Info("constraint profile created", "profile", p.GetName())
	return &operatorpb.CreateConstraintProfileResponse{Profile: p, Warnings: warns}, nil
}

// GetConstraintProfile returns one profile.
func (s *Service) GetConstraintProfile(_ context.Context, req *operatorpb.GetConstraintProfileRequest) (*operatorpb.GetConstraintProfileResponse, error) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	p, ok := s.store.profiles[req.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "profile %q not found", req.GetName())
	}
	return &operatorpb.GetConstraintProfileResponse{Profile: p}, nil
}

// ListConstraintProfiles returns all profiles ordered by name.
func (s *Service) ListConstraintProfiles(context.Context, *operatorpb.ListConstraintProfilesRequest) (*operatorpb.ListConstraintProfilesResponse, error) {
	s.store.mu.RLock()
	defer s.store.mu.RUnlock()
	out := &operatorpb.ListConstraintProfilesResponse{}
	for _, k := range sortedKeys(s.store.profiles) {
		out.Profiles = append(out.Profiles, s.store.profiles[k])
	}
	return out, nil
}

// DeleteConstraintProfile removes a profile.
func (s *Service) DeleteConstraintProfile(_ context.Context, req *operatorpb.DeleteConstraintProfileRequest) (*operatorpb.DeleteConstraintProfileResponse, error) {
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	if _, ok := s.store.profiles[req.GetName()]; !ok {
		return nil, status.Errorf(codes.NotFound, "profile %q not found", req.GetName())
	}
	delete(s.store.profiles, req.GetName())
	s.log.Info("constraint profile deleted", "profile", req.GetName())
	return &operatorpb.DeleteConstraintProfileResponse{}, nil
}
