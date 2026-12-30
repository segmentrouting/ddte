// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sldecode

import (
	"encoding/binary"
	"fmt"
	"math"
	"net/netip"
	"strings"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology/normalize"
	sl "github.com/segmentrouting/ddte/third_party/cisco-service-layer/gen/go"
)

// Flag bits that are read from the Service Layer's raw flag fields.
const (
	// prefixFlagR is the R (re-advertised) flag of the IS-IS prefix attribute
	// flags, RFC 7794 section 2.1: the most significant bit is X, then R, N.
	prefixFlagR = 0x40
	// endXFlagB is the B (backup) flag of an IS-IS SRv6 End.X SID, RFC 9352
	// section 8.1.
	endXFlagB = 0x80
	// delayFlagA is the A (anomalous) flag of a link delay, RFC 8571.
	delayFlagA = 0x80
	// msdBaseSIDDepth is the node MSD type for the base MPLS imposition / SRH
	// maximum SID depth.
	msdBaseSIDDepth = 1
)

// Standard application bits as they stand in the first octet of the wire mask
// (RFC 8919, section 3).
const (
	appRSVPTE   = 0x80
	appSRPolicy = 0x40
	appLFA      = 0x20
	appFlexAlgo = 0x10
)

// systemID renders a six-byte IS-IS system ID as GoBMP does: hex in three
// dotted groups.
func systemID(b []byte) (string, error) {
	if len(b) != 6 {
		return "", fmt.Errorf("system ID has %d bytes, want 6", len(b))
	}
	return fmt.Sprintf("%02x%02x.%02x%02x.%02x%02x", b[0], b[1], b[2], b[3], b[4], b[5]), nil
}

// isisID reads the router ID of a node descriptor.
func isisID(n *sl.SLBgplsTopoNode) (string, error) {
	id := n.GetIsisNodeId()
	if id == nil {
		return "", fmt.Errorf("the node is not an IS-IS node")
	}
	for _, x := range id.GetPsnId() {
		if x != 0 {
			return "", fmt.Errorf("pseudonode %x is not supported", id.GetPsnId())
		}
	}
	return systemID(id.GetSystemId())
}

// addr renders raw address bytes: 4 as a dotted quad, 16 as IPv6. Empty is "".
func addr(b []byte) (string, error) {
	switch len(b) {
	case 0:
		return "", nil
	case 4, 16:
		a, _ := netip.AddrFromSlice(b)
		return a.String(), nil
	}
	return "", fmt.Errorf("address has %d bytes", len(b))
}

// areaID renders an IS-IS area as GoBMP does: the first octet, then groups of
// two, so 49 01 01 is 49.0101.
func areaID(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	var s strings.Builder
	fmt.Fprintf(&s, "%02x", b[0])
	for i := 1; i < len(b); i += 2 {
		s.WriteByte('.')
		for j := i; j < i+2 && j < len(b); j++ {
			fmt.Fprintf(&s, "%02x", b[j])
		}
	}
	return s.String()
}

// bigEndian reads 1 to 4 bytes as one number.
func bigEndian(b []byte) (uint32, error) {
	if len(b) == 0 || len(b) > 4 {
		return 0, fmt.Errorf("a number of %d bytes", len(b))
	}
	var v uint32
	for _, x := range b {
		v = v<<8 | uint32(x)
	}
	return v, nil
}

// firstByte reads the single-byte fields of a Flex-Algo definition.
func firstByte(b []byte) uint32 {
	if len(b) == 0 {
		return 0
	}
	return uint32(b[0])
}

func bytesToUint32s(b []byte) []uint32 {
	out := make([]uint32, len(b))
	for i, x := range b {
		out[i] = uint32(x)
	}
	return out
}

func mtIDs(ms []*sl.SLBgplsTopoMtId) []uint32 {
	var out []uint32
	for _, m := range ms {
		out = append(out, m.GetMtId())
	}
	return out
}

// mtID reads the MT ID of a descriptor: none when the descriptor has none.
func mtID(m *sl.SLBgplsTopoMtId) []uint32 {
	if m == nil {
		return nil
	}
	return []uint32{m.GetMtId()}
}

func structure(s *sl.SLSrv6SidStruct) *normalize.SIDStructure {
	if s == nil {
		return nil
	}
	return &normalize.SIDStructure{
		LocatorBlockLength: s.GetLocatorBlockLen(), LocatorNodeLength: s.GetLocatorNodeLen(),
		FunctionLength: s.GetFunctionLen(), ArgumentLength: s.GetArgLen(),
	}
}

// bandwidth turns the 4-byte IEEE float of the maximum link bandwidth, in
// bytes per second, into bits per second.
func bandwidth(b []byte) (uint64, error) {
	if len(b) != 4 {
		return 0, fmt.Errorf("bandwidth has %d bytes, want 4", len(b))
	}
	f := math.Float32frombits(binary.BigEndian.Uint32(b))
	if f < 0 || math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
		return 0, fmt.Errorf("bandwidth %v", f)
	}
	return uint64(math.Round(float64(f) * 8)), nil
}

// wireMask returns a bit mask the Service Layer reports as a 32-bit word in
// the order it keeps it (least significant octet first) in the order of the
// RFC 8919 wire format, whose first octet carries the standard bits.
func wireMask(b []byte) []byte {
	out := make([]byte, len(b))
	for i, x := range b {
		out[len(b)-1-i] = x
	}
	return out
}

func nonZero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return true
		}
	}
	return false
}

func applications(sabm []byte) []topologypb.LinkApplication {
	w := wireMask(sabm)
	if len(w) == 0 {
		return nil
	}
	var out []topologypb.LinkApplication
	for _, a := range []struct {
		bit byte
		app topologypb.LinkApplication
	}{
		{appRSVPTE, topologypb.LinkApplication_LINK_APPLICATION_RSVP_TE},
		{appSRPolicy, topologypb.LinkApplication_LINK_APPLICATION_SR_POLICY},
		{appLFA, topologypb.LinkApplication_LINK_APPLICATION_LOOP_FREE_ALTERNATE},
		{appFlexAlgo, topologypb.LinkApplication_LINK_APPLICATION_FLEX_ALGO},
	} {
		if w[0]&a.bit != 0 {
			out = append(out, a.app)
		}
	}
	return out
}

func asla(a *sl.SLBgplsTopoAslaAttr) normalize.ASLA {
	out := normalize.ASLA{Applications: applications(a.GetSabm())}
	if nonZero(a.GetUdabm()) {
		out.UserDefined = wireMask(a.GetUdabm())
	}
	if m := a.GetTeDefMetric(); m != nil {
		v := m.GetMetric()
		out.TEMetric = &v
	}
	if d := a.GetMinMaxLinkDelay(); d != nil {
		lo, hi := d.GetMin(), d.GetMax()
		out.DelayMin, out.DelayMax = &lo, &hi
	}
	if g := a.GetExtAdminGroup(); g != nil {
		out.ExtAdminGroup = append(out.ExtAdminGroup, g.GetGroup()...)
	}
	if s := a.GetSrlg(); s != nil {
		out.SRLGs = append(out.SRLGs, s.GetSrlgVal()...)
	}
	return out
}
