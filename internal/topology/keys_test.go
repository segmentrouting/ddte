// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package topology

import "testing"

// The key formats are a contract between adapters, the store and the apps, so
// a change to one must be deliberate and shows up here.
func TestKeyFormats(t *testing.T) {
	id := uint32(8)
	node := NodeKey(0, "0000.0000.0016")
	tests := []struct{ name, got, want string }{
		{"node", node, "0_0000.0000.0016"},
		{"link end by id", LinkEnd(&id, "10.1.1.124"), "id8"},
		{"link end by ip", LinkEnd(nil, "10.1.1.124"), "ip10.1.1.124"},
		{"link", LinkKey(0, 2, node, "id8", NodeKey(0, "0000.0000.0032"), "id5"), "0_mt2_0_0000.0000.0016_id8_0_0000.0000.0032_id5"},
		{"bgp node", BgpNodeKey(100009, "10.109.9.1"), "100009_10.109.9.1"},
		{"peering link", PeeringLinkKey(node, "10.1.1.1", "10.1.1.2"), "0_0000.0000.0016_10.1.1.1_10.1.1.2"},
		{"prefix", PrefixKey("10.0.0.29", 32, ""), "10.0.0.29/32"},
		{"vpn prefix", PrefixKey("10.9.9.0", 24, "0:0"), "10.9.9.0/24_0:0"},
		{"advertisement", AdvertisementKey("10.0.0.29/32", node, "isis-l2"), "10.0.0.29/32_0_0000.0000.0016_isis-l2"},
	}
	for _, tc := range tests {
		if tc.got != tc.want {
			t.Errorf("%s key = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
	// The same link in the two MTs must not collide.
	if LinkKey(0, 0, "a", "id1", "b", "id2") == LinkKey(0, 2, "a", "id1", "b", "id2") {
		t.Error("MT 0 and MT 2 links share a key")
	}
}
