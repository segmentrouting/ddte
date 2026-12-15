// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package agentlinux

import "net/netip"

// Mode is a seg6 encapsulation mode, with the kernel's values
// (SEG6_IPTUN_MODE_*).
type Mode int

// The modes the agent programs.
const (
	// ModeEncap is H.Encaps: an outer IPv6 header and an SRH with every segment.
	ModeEncap Mode = 1
	// ModeEncapRed is H.Encaps.Red: the first segment is the outer destination
	// and the SRH holds the rest, or is left out when there is only one.
	ModeEncapRed Mode = 3
)

// KernelRoute is a route with a seg6 encapsulation, as the agent programs it.
type KernelRoute struct {
	Prefix    netip.Prefix
	Table     int
	Interface string
	Mode      Mode
	// Segments are in path order: the first is the first carrier the packet
	// visits (the outer destination).
	Segments []netip.Addr
}

// Kernel is the routing table the agent programs. The agent only ever reads or
// removes the routes it owns, which carry its netlink protocol number.
type Kernel interface {
	// Replace installs the route, atomically replacing any route for the same
	// prefix and table, so a replacement never leaves a gap.
	Replace(KernelRoute) error
	// Delete removes the route; a route that is already gone is not an error.
	Delete(KernelRoute) error
	// Owned lists the routes the agent owns in a table.
	Owned(table int) ([]KernelRoute, error)
}
