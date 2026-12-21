// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"net/netip"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
)

// maxSRHSegments is what the 8-bit Hdr Ext Len allows (RFC 8754): 2 per segment.
const maxSRHSegments = 127

// Next Header values of the encapsulated packet.
const (
	nextIPv4     = 4
	nextIPv6     = 41
	nextEthernet = 143
)

// buildSRH writes an RFC 8754 Segment Routing Header for the segments in list
// order (first to visit first). The list is stored last-to-first, as the RFC
// says. segmentsLeft is the index of the active segment: len(segments) for a
// reduced encapsulation, whose first segment rides in the outer destination
// address and is not in the list, and len(segments)-1 for a full one.
func buildSRH(segments []netip.Addr, segmentsLeft, nextHeader byte) []byte {
	n := len(segments)
	b := make([]byte, 8, 8+16*n)
	b[0] = nextHeader
	b[1] = byte(2 * n) // length in 8-byte units, not counting the first 8 bytes
	b[2] = 4           // routing type: Segment Routing
	b[3] = segmentsLeft
	b[4] = byte(n - 1) // last entry
	// b[5] flags and b[6:8] tag are zero.
	for i := n - 1; i >= 0; i-- {
		a := segments[i].As16()
		b = append(b, a[:]...)
	}
	return b
}

// nextHeaderFor is the Next Header of the SRH: what follows the outer header.
func nextHeaderFor(flavor commonpb.EncapFlavor, dest netip.Prefix) byte {
	switch flavor {
	case commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_L2, commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_L2_RED:
		return nextEthernet
	}
	if dest.Addr().Is4() {
		return nextIPv4
	}
	return nextIPv6
}

func isReduced(f commonpb.EncapFlavor) bool {
	return f == commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_RED || f == commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_L2_RED
}

// chooseFlavor picks the encapsulation: the endpoint's first reduced flavor,
// else its first flavor, else H.Encaps.Red when it declared none. The encoder
// sizes an SRH for a reduced encapsulation, and a reduced one is the smallest.
func chooseFlavor(c *commonpb.Capabilities) commonpb.EncapFlavor {
	flavors := c.GetEncapFlavors()
	for _, f := range flavors {
		if isReduced(f) {
			return f
		}
	}
	for _, f := range flavors {
		if f != commonpb.EncapFlavor_ENCAP_FLAVOR_UNSPECIFIED {
			return f
		}
	}
	return commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_RED
}
