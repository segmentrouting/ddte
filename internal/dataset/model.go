// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package dataset

import (
	"encoding/json"
	"fmt"
	"path/filepath"
)

// IS-IS protocol IDs in BGP-LS, and the protocol ID of a BGP link.
const (
	protoISISL1 = 1
	protoISISL2 = 2
	protoBGP    = 7
)

// ComputeModel derives the model counts from the JSON Lines files under dir.
// It applies the counting rules in docs/notes/jalapeno-graph-mapping.md
// directly to the messages. It shares nothing with the topology service, which
// is the point: the manifest is a second opinion on it.
func ComputeModel(dir string) (ModelCounts, error) {
	m := ModelCounts{SRv6SIDsByAlgorithm: map[int]int{}}
	path := func(topic string) string { return filepath.Join(dir, FileName(topic)) }

	type router struct {
		Domain int
		ID     string
	}
	routers := map[router]bool{}
	igpASNs := map[uint32]bool{}
	err := EachMessage(path("ls_node"), func(b []byte) error {
		var n struct {
			DomainID    int    `json:"domain_id"`
			IGPRouterID string `json:"igp_router_id"`
			ASN         uint32 `json:"asn"`
		}
		if err := json.Unmarshal(b, &n); err != nil {
			return err
		}
		routers[router{n.DomainID, n.IGPRouterID}] = true
		igpASNs[n.ASN] = true
		return nil
	})
	if err != nil {
		return m, err
	}
	m.IGPRouters = len(routers)

	err = EachMessage(path("ls_link"), func(b []byte) error {
		var l struct {
			ProtocolID int `json:"protocol_id"`
			MTID       *struct {
				MTID int `json:"mt_id"`
			} `json:"mt_id_tlv"`
			Delay *json.RawMessage `json:"unidir_link_delay"`
		}
		if err := json.Unmarshal(b, &l); err != nil {
			return err
		}
		switch l.ProtocolID {
		case protoBGP:
			m.EPEPeeringLinks++
		case protoISISL1, protoISISL2:
			if l.MTID != nil && l.MTID.MTID == 2 {
				m.ISISLinks.MT2++
			} else {
				m.ISISLinks.MT0++
			}
			if l.Delay == nil {
				m.ISISLinksWithoutDelay++
			}
		}
		return nil
	})
	if err != nil {
		return m, err
	}

	// A router in both IS-IS levels advertises each SID at both, which is two
	// messages and one SID, so count each (domain, router, SID) once.
	seenSID := map[string]bool{}
	err = EachMessage(path("ls_srv6_sid"), func(b []byte) error {
		var s struct {
			DomainID    uint32 `json:"domain_id"`
			IGPRouterID string `json:"igp_router_id"`
			SID         string `json:"srv6_sid"`
			Behavior    struct {
				Algo int `json:"algo"`
			} `json:"srv6_endpoint_behavior"`
		}
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		id := fmt.Sprintf("%d|%s|%s", s.DomainID, s.IGPRouterID, s.SID)
		if seenSID[id] {
			return nil
		}
		seenSID[id] = true
		m.SRv6SIDsByAlgorithm[s.Behavior.Algo]++
		return nil
	})
	if err != nil {
		return m, err
	}

	type speaker struct {
		ASN uint32
		ID  string
	}
	external := map[speaker]bool{}
	err = EachMessage(path("peer"), func(b []byte) error {
		var p struct {
			LocalASN    uint32 `json:"local_asn"`
			RemoteASN   uint32 `json:"remote_asn"`
			LocalBGPID  string `json:"local_bgp_id"`
			RemoteBGPID string `json:"remote_bgp_id"`
		}
		if err := json.Unmarshal(b, &p); err != nil {
			return err
		}
		m.Peers.Total++
		if p.LocalASN == p.RemoteASN {
			m.Peers.IBGP++
			return nil
		}
		for _, s := range []speaker{{p.LocalASN, p.LocalBGPID}, {p.RemoteASN, p.RemoteBGPID}} {
			if !igpASNs[s.ASN] {
				external[s] = true
			}
		}
		return nil
	})
	if err != nil {
		return m, fmt.Errorf("peer: %w", err)
	}
	m.BGPNodes = len(external)
	return m, nil
}
