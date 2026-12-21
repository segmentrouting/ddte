// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"errors"
	"fmt"
	"net/netip"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	"github.com/segmentrouting/ddte/pkg/graph"
)

// Resolution errors. The session layer maps them to API statuses: ErrInvalid to
// INVALID_ARGUMENT, ErrNoRoute and ErrUnknownService to NO_PATH.
var (
	// ErrInvalid means an address, prefix or destination is malformed or not a
	// unicast target.
	ErrInvalid = errors.New("invalid address")
	// ErrNoRoute means no advertised prefix covers the address or prefix.
	ErrNoRoute = errors.New("no advertised prefix covers it")
	// ErrUnknownService means the service name is not configured.
	ErrUnknownService = errors.New("unknown service")
)

// Resolver turns what an endpoint names into routers of the topology. The
// endpoint never names a router: the Endpoint API must not expose topology.
type Resolver struct {
	Graph *graph.Graph
	// Services maps a service name to the prefix it resolves to, the static map
	// the v0.1 brief specifies.
	Services map[string]netip.Prefix
}

// Target is a resolved destination.
type Target struct {
	// Prefix is the advertised prefix that covers the destination. It is what
	// the endpoint installs its route for, not the address it asked about.
	Prefix netip.Prefix
	// Routers are the node keys that advertise it. More than one means the
	// prefix is anycast, and the cheapest is chosen at computation time.
	Routers []string
}

// Source resolves an endpoint's source address to the router it attaches to:
// the router that advertises the longest prefix covering the address.
func (r *Resolver) Source(addr string) (Target, error) {
	a, err := parseAddr(addr)
	if err != nil {
		return Target{}, err
	}
	return r.lookup(netip.PrefixFrom(a, a.BitLen()))
}

// Destination resolves an address, a prefix or a service name.
func (r *Resolver) Destination(d *commonpb.Destination) (Target, error) {
	switch t := d.GetTarget().(type) {
	case *commonpb.Destination_Address:
		a, err := parseAddr(t.Address)
		if err != nil {
			return Target{}, err
		}
		return r.lookup(netip.PrefixFrom(a, a.BitLen()))
	case *commonpb.Destination_Prefix:
		p, err := netip.ParsePrefix(t.Prefix)
		if err != nil {
			return Target{}, fmt.Errorf("%w: prefix %q", ErrInvalid, t.Prefix)
		}
		return r.lookup(p)
	case *commonpb.Destination_ServiceName:
		p, ok := r.Services[t.ServiceName]
		if !ok {
			return Target{}, ErrUnknownService
		}
		return r.lookup(p)
	}
	return Target{}, fmt.Errorf("%w: no destination", ErrInvalid)
}

func (r *Resolver) lookup(q netip.Prefix) (Target, error) {
	if err := checkPrefix(q); err != nil {
		return Target{}, err
	}
	m, ok := r.Graph.Lookup(q)
	if !ok {
		return Target{}, ErrNoRoute
	}
	return Target{Prefix: m.Prefix, Routers: m.Routers}, nil
}

// parseAddr parses a unicast address. An IPv4-mapped IPv6 address is treated as
// the IPv4 address, and a zone is refused: a scoped address means nothing
// beyond the host that wrote it.
func parseAddr(s string) (netip.Addr, error) {
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("%w: %q", ErrInvalid, s)
	}
	if a.Zone() != "" {
		return netip.Addr{}, fmt.Errorf("%w: zone in %q", ErrInvalid, s)
	}
	a = a.Unmap()
	if err := checkPrefix(netip.PrefixFrom(a, a.BitLen())); err != nil {
		return netip.Addr{}, err
	}
	return a, nil
}

// checkPrefix refuses what cannot be a unicast destination or source network.
func checkPrefix(p netip.Prefix) error {
	a := p.Addr()
	switch {
	case !p.IsValid(), a.IsUnspecified(), a.IsMulticast(), a.IsLoopback(), a.IsLinkLocalUnicast():
		return fmt.Errorf("%w: %s", ErrInvalid, p)
	}
	return nil
}
