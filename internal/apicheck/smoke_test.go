// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package apicheck

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	commonv1 "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointv1 "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	identityv1 "github.com/segmentrouting/ddte/api/gen/go/ddte/identity/v1alpha1"
	operatorv1 "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	topologyv1 "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

// roundTrip marshals m and unmarshals it into a fresh message of the same
// type, so a generated type that cannot encode or decode fails here.
func roundTrip[M proto.Message](t *testing.T, m M, fresh M) M {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := proto.Unmarshal(b, fresh); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !proto.Equal(m, fresh) {
		t.Fatalf("round trip changed the message:\n got %v\nwant %v", fresh, m)
	}
	return fresh
}

// packages maps each generated package directory under api/gen/go to a check
// that uses it. TestEveryGeneratedPackageIsCovered fails if a package exists
// that is not listed here, so a new API package cannot ship unimported.
var packages = map[string]func(t *testing.T){
	"ddte/common/v1alpha1": func(t *testing.T) {
		// An unset optional measured value must stay unset: unknown is not zero.
		got := roundTrip(t,
			&commonv1.PathResult{PathId: "p1", Metrics: &commonv1.MetricSummary{IgpMetric: 10}},
			&commonv1.PathResult{})
		if got.GetMetrics().DelayUs != nil {
			t.Errorf("unset delay_us came back set: %v", got.GetMetrics().DelayUs)
		}
	},
	"ddte/endpoint/v1alpha1": func(t *testing.T) {
		roundTrip(t, &endpointv1.SessionRequest{Payload: &endpointv1.SessionRequest_Hello{
			Hello: &endpointv1.Hello{SourceAddresses: []string{"2001:db8::1"}},
		}}, &endpointv1.SessionRequest{})
		if endpointv1.EndpointService_ServiceDesc.ServiceName == "" {
			t.Error("EndpointService descriptor is empty")
		}
	},
	"ddte/identity/v1alpha1": func(t *testing.T) {
		roundTrip(t, &identityv1.AuthorizeRequest{PrincipalId: "dev"}, &identityv1.AuthorizeRequest{})
		if identityv1.IdentityService_ServiceDesc.ServiceName == "" {
			t.Error("IdentityService descriptor is empty")
		}
	},
	"ddte/operator/v1alpha1": func(t *testing.T) {
		roundTrip(t, &operatorv1.ConstraintProfile{Name: "low-latency", Cost: "link.delay_us"},
			&operatorv1.ConstraintProfile{})
		if operatorv1.AttributeService_ServiceDesc.ServiceName == "" ||
			operatorv1.ConstraintProfileService_ServiceDesc.ServiceName == "" {
			t.Error("operator service descriptor is empty")
		}
	},
	"ddte/topology/v1alpha1": func(t *testing.T) {
		// A link with no delay must not come back with delay 0.
		got := roundTrip(t, &topologyv1.Link{Key: "l1", IgpMetric: 10}, &topologyv1.Link{})
		if got.DelayUs != nil {
			t.Errorf("unset delay_us came back set: %v", got.DelayUs)
		}
		if topologyv1.TopologyService_ServiceDesc.ServiceName == "" {
			t.Error("TopologyService descriptor is empty")
		}
	},
}

func TestGeneratedPackagesAreUsable(t *testing.T) {
	for dir, check := range packages {
		t.Run(dir, check)
	}
}

// repoRoot is the repository root, two levels above this package.
func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// TestEveryGeneratedPackageIsCovered fails when api/gen/go holds a package
// that the smoke test does not import.
func TestEveryGeneratedPackageIsCovered(t *testing.T) {
	gen := filepath.Join(repoRoot(t), "api", "gen", "go")
	found := map[string]bool{}
	err := filepath.WalkDir(gen, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".pb.go") {
			rel, err := filepath.Rel(gen, filepath.Dir(path))
			if err != nil {
				return err
			}
			found[filepath.ToSlash(rel)] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for dir := range found {
		if _, ok := packages[dir]; !ok {
			t.Errorf("generated package %s is not covered by the smoke test", dir)
		}
	}
	for dir := range packages {
		if !found[dir] {
			t.Errorf("smoke test covers %s, which is not in api/gen/go", dir)
		}
	}
}

// TestIdentityIsInternalOnly enforces the rule in api/AGENTS.md: no other API
// package imports ddte.identity, so it cannot leak onto an external surface.
func TestIdentityIsInternalOnly(t *testing.T) {
	proto := filepath.Join(repoRoot(t), "api", "proto", "ddte")
	for _, pkg := range []string{"common", "endpoint", "topology", "operator"} {
		err := filepath.WalkDir(filepath.Join(proto, pkg), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".proto") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(src), "ddte/identity/") {
				t.Errorf("%s imports ddte.identity, which is internal-only", pkg)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
