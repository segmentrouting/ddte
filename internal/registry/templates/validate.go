// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package templates

import (
	"fmt"
	"regexp"
	"strings"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/bandwidth"
	"github.com/segmentrouting/ddte/internal/registry/caller"
)

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)

// validateShape checks everything about a template except its CEL, which is
// compiled against the attribute definitions available at creation.
func validateShape(p *registrypb.IntentTemplate) error {
	inv := func(format string, args ...any) error { return caller.Invalid(fmt.Sprintf(format, args...)) }
	switch {
	case p == nil:
		return inv("intent template is required")
	case !nameRE.MatchString(p.GetName()):
		return inv("name must be lower case letters, digits, '-' or '_', starting with a letter, up to 63 characters")
	case len(p.GetDescription()) > MaxDescriptionLen:
		return inv("description is too long")
	case len(p.GetNodeFilter()) > MaxExprLen || len(p.GetLinkFilter()) > MaxExprLen || len(p.GetCost()) > MaxExprLen:
		return inv("expression is longer than %d bytes", MaxExprLen)
	case p.GetFlexAlgo() != 0 && (p.GetFlexAlgo() < 128 || p.GetFlexAlgo() > 255):
		return inv("flex_algo must be 0 (unset) or in 128..255")
	case commonpb.Diversity_name[int32(p.GetDefaultDiversity())] == "":
		return inv("default_diversity is not a known value")
	case len(p.GetWaypointNodeKeys()) > MaxWaypoints:
		return inv("at most %d waypoints", MaxWaypoints)
	}
	seen := map[string]bool{}
	for _, w := range p.GetWaypointNodeKeys() {
		if strings.TrimSpace(w) == "" || len(w) > MaxKeyLen {
			return inv("waypoint_node_keys entries must be non-empty and at most %d bytes", MaxKeyLen)
		}
		if seen[w] {
			return inv("waypoint %q appears twice", w)
		}
		seen[w] = true
	}
	return nil
}

// validateColor checks a color entry: a non-zero color, the name of a
// template (that it exists is the database's check), and defaults a request of
// that color may override.
func validateColor(e *registrypb.ColorEntry) error {
	inv := func(format string, args ...any) error { return caller.Invalid(fmt.Sprintf(format, args...)) }
	switch {
	case e == nil:
		return inv("entry is required")
	case e.GetColor() == 0:
		return inv("color must be non-zero")
	case !nameRE.MatchString(e.GetTemplateName()):
		return inv("template_name must name an intent template")
	}
	setup, hold := e.DefaultReservationSetupPriority, e.DefaultReservationHoldPriority
	if setup != nil && *setup > bandwidth.MaxPriority {
		return inv("default_reservation_setup_priority must be 0 to %d", bandwidth.MaxPriority)
	}
	if hold != nil && *hold > bandwidth.MaxPriority {
		return inv("default_reservation_hold_priority must be 0 to %d", bandwidth.MaxPriority)
	}
	if setup != nil && hold != nil && *hold > *setup {
		return inv("the hold priority must not be weaker than the setup priority (numerically larger)")
	}
	if bw := e.DefaultBandwidthBps; bw != nil && (*bw == 0 || *bw > bandwidth.MaxBandwidthBps) {
		return inv("default_bandwidth_bps must be 1 to %d", bandwidth.MaxBandwidthBps)
	}
	switch e.GetDefaultAssociationType() {
	case commonpb.AssociationType_ASSOCIATION_TYPE_UNSPECIFIED,
		commonpb.AssociationType_ASSOCIATION_TYPE_DISJOINT,
		commonpb.AssociationType_ASSOCIATION_TYPE_CO_ROUTED:
	default:
		return inv("default_association_type must be unset, DISJOINT or CO_ROUTED")
	}
	return nil
}
