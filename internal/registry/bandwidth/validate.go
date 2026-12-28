// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/types/known/timestamppb"

	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
)

// linkReq is one validated link of a request.
type linkReq struct {
	Key string
	Bps uint64
	// Capacity is the capacity the agent reports for the link, nil if none.
	Capacity *uint64
}

// validateLinks checks the links of a request and returns them in key order.
// It needs at least one link, at most MaxLinksPerRequest, each named once with
// a non-empty key of at most MaxLinkKeyBytes bytes of valid text, an amount
// from 1 to MaxBandwidthBps, and a reported capacity, if any, of at most
// MaxBandwidthBps.
func validateLinks(links []*registrypb.LinkBandwidth) ([]linkReq, error) {
	if len(links) == 0 {
		return nil, invalid("the request names no links")
	}
	if len(links) > MaxLinksPerRequest {
		return nil, invalid(fmt.Sprintf("the request names %d links; the most allowed is %d", len(links), MaxLinksPerRequest))
	}
	out := make([]linkReq, 0, len(links))
	seen := make(map[string]bool, len(links))
	for i, l := range links {
		key := l.GetLinkKey()
		switch {
		case key == "":
			return nil, invalid(fmt.Sprintf("link %d has an empty link_key", i))
		case len(key) > MaxLinkKeyBytes:
			return nil, invalid(fmt.Sprintf("link %d: link_key is longer than %d bytes", i, MaxLinkKeyBytes))
		case !utf8.ValidString(key) || strings.ContainsRune(key, 0):
			return nil, invalid(fmt.Sprintf("link %d: link_key is not valid text", i))
		case seen[key]:
			return nil, invalid(fmt.Sprintf("link %d: link_key %q appears twice", i, key))
		}
		seen[key] = true
		if l.GetBandwidthBps() == 0 || l.GetBandwidthBps() > MaxBandwidthBps {
			return nil, invalid(fmt.Sprintf("link %d: bandwidth_bps must be from 1 to %d", i, MaxBandwidthBps))
		}
		lr := linkReq{Key: key, Bps: l.GetBandwidthBps()}
		if l.LinkCapacityBps != nil {
			c := l.GetLinkCapacityBps()
			if c > MaxBandwidthBps {
				return nil, invalid(fmt.Sprintf("link %d: link_capacity_bps is larger than %d", i, MaxBandwidthBps))
			}
			lr.Capacity = &c
		}
		out = append(out, lr)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// validatePriorities checks the setup and hold priorities: each 0 to
// MaxPriority, and the hold never weaker than the setup (numerically no larger).
func validatePriorities(setup, hold uint32) error {
	if setup > MaxPriority || hold > MaxPriority {
		return invalid(fmt.Sprintf("priorities run from 0 to %d", MaxPriority))
	}
	if hold > setup {
		return invalid("hold_priority must not be weaker than setup_priority (numerically larger)")
	}
	return nil
}

// validateTimes checks a reservation's times. v1.0 admits only an immediate
// reservation, so a start_time answers UNIMPLEMENTED. An end_time must be a
// valid time after now. It returns the end time, or nil if unset.
func validateTimes(start, end *timestamppb.Timestamp, now time.Time) (*time.Time, error) {
	if start != nil {
		return nil, unimplemented("scheduled reservations are not implemented: leave start_time unset")
	}
	if end == nil {
		return nil, nil
	}
	if err := end.CheckValid(); err != nil {
		return nil, invalid("end_time is not a valid time")
	}
	t := end.AsTime()
	if !t.After(now) {
		return nil, invalid("end_time must be after the current time")
	}
	return &t, nil
}
