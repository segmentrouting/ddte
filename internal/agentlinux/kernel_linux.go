// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

//go:build linux

package agentlinux

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"

	"github.com/vishvananda/netlink"
)

// netlinkKernel programs routes through netlink.
type netlinkKernel struct {
	h        *netlink.Handle
	protocol int
}

// NewKernel returns a Kernel for the host's network namespace. Every route it
// writes carries protocol, which is how it recognizes its own.
func NewKernel(protocol int) (Kernel, error) {
	h, err := netlink.NewHandle()
	if err != nil {
		return nil, fmt.Errorf("netlink: %w", err)
	}
	return &netlinkKernel{h: h, protocol: protocol}, nil
}

// NewKernelIn is NewKernel for the namespace a handle was made in.
func NewKernelIn(h *netlink.Handle, protocol int) Kernel {
	return &netlinkKernel{h: h, protocol: protocol}
}

func ipNet(p netip.Prefix) *net.IPNet {
	return &net.IPNet{IP: net.IP(p.Addr().AsSlice()), Mask: net.CIDRMask(p.Bits(), p.Addr().BitLen())}
}

func (k *netlinkKernel) route(r KernelRoute) (*netlink.Route, error) {
	link, err := k.h.LinkByName(r.Interface)
	if err != nil {
		return nil, fmt.Errorf("interface %q: %w", r.Interface, err)
	}
	// netlink wants the segments in SRH order, which is the reverse of path
	// order: element 0 is the last segment.
	segs := make([]net.IP, len(r.Segments))
	for i, s := range r.Segments {
		segs[len(segs)-1-i] = net.IP(s.AsSlice())
	}
	return &netlink.Route{
		LinkIndex: link.Attrs().Index, Dst: ipNet(r.Prefix), Table: r.Table, Protocol: netlink.RouteProtocol(k.protocol),
		Encap: &netlink.SEG6Encap{Mode: int(r.Mode), Segments: segs},
	}, nil
}

func (k *netlinkKernel) Replace(r KernelRoute) error {
	rt, err := k.route(r)
	if err != nil {
		return err
	}
	if err := k.h.RouteReplace(rt); err != nil {
		return fmt.Errorf("replace route %s: %w", r.Prefix, err)
	}
	return nil
}

func (k *netlinkKernel) Delete(r KernelRoute) error {
	rt, err := k.route(r)
	if err != nil {
		// A vanished interface took its routes with it.
		if errors.Is(err, netlink.LinkNotFoundError{}) {
			return nil
		}
		return err
	}
	// The kernel finds the route by destination, table and protocol; the
	// encapsulation is not part of the key.
	rt.Encap = nil
	if err := k.h.RouteDel(rt); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("delete route %s: %w", r.Prefix, err)
	}
	return nil
}

func (k *netlinkKernel) Owned(table int) ([]KernelRoute, error) {
	routes, err := k.h.RouteListFiltered(netlink.FAMILY_ALL,
		&netlink.Route{Table: table, Protocol: netlink.RouteProtocol(k.protocol)},
		netlink.RT_FILTER_TABLE|netlink.RT_FILTER_PROTOCOL)
	if err != nil {
		return nil, fmt.Errorf("list routes: %w", err)
	}
	var out []KernelRoute
	for _, rt := range routes {
		if rt.Dst == nil {
			continue
		}
		prefix, ok := netip.AddrFromSlice(rt.Dst.IP)
		if !ok {
			continue
		}
		ones, _ := rt.Dst.Mask.Size()
		kr := KernelRoute{Prefix: netip.PrefixFrom(prefix.Unmap(), ones), Table: rt.Table}
		if link, err := k.h.LinkByIndex(rt.LinkIndex); err == nil {
			kr.Interface = link.Attrs().Name
		}
		if enc, ok := rt.Encap.(*netlink.SEG6Encap); ok {
			kr.Mode = Mode(enc.Mode)
			for i := len(enc.Segments) - 1; i >= 0; i-- {
				if a, ok := netip.AddrFromSlice(enc.Segments[i]); ok {
					kr.Segments = append(kr.Segments, a)
				}
			}
		}
		out = append(out, kr)
	}
	return out, nil
}
