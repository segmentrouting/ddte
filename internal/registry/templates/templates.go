// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package templates is ddte-registry's intent template service: the operators'
// intent templates and the color map, stored in Postgres and watched by every
// TE agent, so that every agent applies the same template for a color.
//
// A template is always compiled against the built-in node and link fields.
// With a platform configured, the names of operator attributes are checked
// through an optional runtime call to the platform's attribute registry; with
// none, or if that call fails, a template that names an attribute is refused.
// The registry never imports a platform package and starts without one.
package templates

import (
	"context"
	"time"

	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
)

// DefaultAttributeTimeout bounds one read of the platform's attribute
// registry while a template is created.
const DefaultAttributeTimeout = 5 * time.Second

// AttributeSource reads the operator attribute definitions a template may
// name. The registry has one only when a platform is configured.
type AttributeSource interface {
	Attributes(ctx context.Context) ([]*operatorpb.AttributeDefinition, error)
}

// Options configures the service. A zero field takes its default.
type Options struct {
	// Attributes is the platform's attribute registry, or nil if no platform
	// is configured.
	Attributes AttributeSource
	// AttributeTimeout bounds one read of Attributes.
	AttributeTimeout time.Duration
}

func (o Options) withDefaults() Options {
	if o.AttributeTimeout <= 0 {
		o.AttributeTimeout = DefaultAttributeTimeout
	}
	return o
}

// Input limits, enforced at the API boundary.
const (
	// MaxExprLen is the longest CEL expression accepted, in bytes.
	MaxExprLen = 4096
	// MaxWaypoints is the most waypoints a template may name.
	MaxWaypoints = 64
	// MaxKeyLen is the longest waypoint node key accepted.
	MaxKeyLen = 512
	// MaxDescriptionLen is the longest description accepted.
	MaxDescriptionLen = 1024
)
