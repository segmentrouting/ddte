// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package topology

import (
	"fmt"
	"strconv"
)

// Keys are derived from protocol identifiers, never from arrival order, so the
// same router or link gets the same key from every adapter. They are part of
// the contract between adapters, the store and the apps.

// NodeKey is domain ID plus IGP router ID. Protocol and area are left out, so
// a router in IS-IS Level 1 and Level 2 is one Node.
func NodeKey(domainID uint32, igpRouterID string) string {
	return fmt.Sprintf("%d_%s", domainID, igpRouterID)
}

// LinkEnd names one end of a link by interface ID when the source has one and
// by IP address otherwise.
func LinkEnd(id *uint32, ip string) string {
	if id != nil {
		return "id" + strconv.FormatUint(uint64(*id), 10)
	}
	return "ip" + ip
}

// LinkKey is domain ID, MT, local node, local end, remote node and remote end.
// The nodes are given as keys, the ends from LinkEnd.
func LinkKey(domainID, mtID uint32, localNode, localEnd, remoteNode, remoteEnd string) string {
	return fmt.Sprintf("%d_mt%d_%s_%s_%s_%s", domainID, mtID, localNode, localEnd, remoteNode, remoteEnd)
}

// BgpNodeKey is ASN plus BGP router ID.
func BgpNodeKey(asn uint32, routerID string) string {
	return fmt.Sprintf("%d_%s", asn, routerID)
}

// PeeringLinkKey is the local node key plus the local and remote addresses of
// the session or EPE link.
func PeeringLinkKey(localNode, localIP, remoteIP string) string {
	return fmt.Sprintf("%s_%s_%s", localNode, localIP, remoteIP)
}

// PrefixKey is the prefix in CIDR notation, plus the route distinguisher for a
// VPN prefix.
func PrefixKey(prefix string, length uint32, rd string) string {
	k := fmt.Sprintf("%s/%d", prefix, length)
	if rd != "" {
		k += "_" + rd
	}
	return k
}

// AdvertisementKey is the prefix key, the advertiser's key and a discriminator
// that tells apart advertisements of one prefix by one advertiser: the IS-IS
// level for an IGP prefix, the peer address for a BGP prefix.
func AdvertisementKey(prefixKey, advertiser, discriminator string) string {
	return prefixKey + "_" + advertiser + "_" + discriminator
}
