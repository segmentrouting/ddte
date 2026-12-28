// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import (
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
)

// Owner kinds as stored.
const (
	kindSRPolicy  = "sr_policy"
	kindPathClass = "path_class"
)

// maxPathClassBytes bounds a path class ID, which is opaque to the registry.
const maxPathClassBytes = 256

// ownerKey is an owner in the form the database keys reservations by: the
// same owner always gives the same ownerKey, however its addresses are spelled.
type ownerKey struct {
	Kind string
	Key  string
}

func (o ownerKey) String() string { return o.Kind + ":" + o.Key }

// canonicalOwner validates a reservation owner and returns its canonical key.
//
// An SR Policy is its headend, color and endpoint (RFC 9256 section 2.1). The
// addresses are written in one spelling (netip's: IPv6 in lower case with the
// longest run of zeros compressed), so two spellings of one address are one
// owner. A color is non-zero. An empty endpoint is a null endpoint, written
// 0.0.0.0 for an IPv4 headend and :: for an IPv6 one; 0.0.0.0 or :: given
// explicitly are the same. A path class is its ID.
func canonicalOwner(o *commonpb.ReservationOwner) (ownerKey, error) {
	switch v := o.GetOwner().(type) {
	case *commonpb.ReservationOwner_SrPolicy:
		p := v.SrPolicy
		head, err := parseAddr(p.GetHeadend())
		if err != nil {
			return ownerKey{}, fmt.Errorf("sr_policy headend: %w", err)
		}
		if p.GetColor() == 0 {
			return ownerKey{}, errors.New("sr_policy color must be non-zero")
		}
		end := p.GetEndpoint()
		var endAddr netip.Addr
		if end == "" {
			endAddr = nullAddr(head)
		} else if endAddr, err = parseAddr(end); err != nil {
			return ownerKey{}, fmt.Errorf("sr_policy endpoint: %w", err)
		}
		return ownerKey{Kind: kindSRPolicy, Key: head.String() + "|" + strconv.FormatUint(uint64(p.GetColor()), 10) + "|" + endAddr.String()}, nil
	case *commonpb.ReservationOwner_PathClass:
		id := v.PathClass.GetClassId()
		if id == "" {
			return ownerKey{}, errors.New("path_class class_id is empty")
		}
		if len(id) > maxPathClassBytes {
			return ownerKey{}, fmt.Errorf("path_class class_id is longer than %d bytes", maxPathClassBytes)
		}
		return ownerKey{Kind: kindPathClass, Key: id}, nil
	default:
		return ownerKey{}, errors.New("owner is not set")
	}
}

// parseAddr reads an IPv4 or IPv6 address, without a zone.
func parseAddr(s string) (netip.Addr, error) {
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("%q is not an IP address", s)
	}
	if a.Zone() != "" {
		return netip.Addr{}, fmt.Errorf("%q has a zone", s)
	}
	return a, nil
}

// nullAddr is the null endpoint in the family of a.
func nullAddr(a netip.Addr) netip.Addr {
	if a.Is4() {
		return netip.IPv4Unspecified()
	}
	return netip.IPv6Unspecified()
}

// owner returns the API form of a stored owner key.
func (o ownerKey) owner() (*commonpb.ReservationOwner, error) {
	switch o.Kind {
	case kindPathClass:
		return &commonpb.ReservationOwner{Owner: &commonpb.ReservationOwner_PathClass{
			PathClass: &commonpb.PathClassKey{ClassId: o.Key}}}, nil
	case kindSRPolicy:
		parts := strings.Split(o.Key, "|")
		if len(parts) != 3 {
			return nil, fmt.Errorf("stored sr_policy key %q is malformed", o.Key)
		}
		color, err := strconv.ParseUint(parts[1], 10, 32)
		if err != nil {
			return nil, fmt.Errorf("stored sr_policy key %q is malformed: %w", o.Key, err)
		}
		return &commonpb.ReservationOwner{Owner: &commonpb.ReservationOwner_SrPolicy{
			SrPolicy: &commonpb.SrPolicyKey{Headend: parts[0], Color: uint32(color), Endpoint: parts[2]}}}, nil
	}
	return nil, fmt.Errorf("stored owner kind %q is unknown", o.Kind)
}
