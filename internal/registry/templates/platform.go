// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package templates

import (
	"context"
	"fmt"

	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
)

// PlatformAttributes reads the attribute definitions from the platform's
// attribute registry over gRPC. It is the registry's only use of the platform,
// an optional integration: a registry with no platform configured never
// builds one, and one whose platform is down refuses only the templates that
// name an attribute.
type PlatformAttributes struct {
	Client operatorpb.AttributeServiceClient
}

// Attributes implements AttributeSource.
func (p PlatformAttributes) Attributes(ctx context.Context) ([]*operatorpb.AttributeDefinition, error) {
	r, err := p.Client.ListAttributes(ctx, &operatorpb.ListAttributesRequest{})
	if err != nil {
		return nil, fmt.Errorf("read the platform's attribute registry: %w", err)
	}
	return r.GetDefinitions(), nil
}
