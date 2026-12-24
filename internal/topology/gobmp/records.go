// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package gobmp

import (
	"bytes"
	"encoding/json"
)

// The structs below hold only the GoBMP fields the normalizer reads.

// mtList accepts the MT ID TLV either as one object (links, prefixes, SIDs)
// or as a list (nodes), both of which GoBMP emits.
type mtList []uint32

func (m *mtList) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if string(b) == "null" {
		return nil
	}
	type one struct {
		MTID uint32 `json:"mt_id"`
	}
	if len(b) > 0 && b[0] == '[' {
		var l []one
		if err := json.Unmarshal(b, &l); err != nil {
			return err
		}
		for _, x := range l {
			*m = append(*m, x.MTID)
		}
		return nil
	}
	var o one
	if err := json.Unmarshal(b, &o); err != nil {
		return err
	}
	*m = mtList{o.MTID}
	return nil
}

type header struct {
	Action    string `json:"action"`
	Timestamp string `json:"timestamp"`
	// RouterIP and PeerIP name the BMP router and the BGP peer a record was
	// learned from. Together they are the record's source. Peer messages carry
	// the router's address here and the peer's as remote_ip.
	RouterIP string `json:"router_ip"`
	PeerIP   string `json:"peer_ip"`
}

func (h header) deleted() bool { return h.Action == "del" }

// down reports a BGP session that went down. GoBMP publishes it as action
// "down" on the peer topic, with only the peer's identity and no local side.
func (h header) down() bool { return h.Action == "down" }

type lsNode struct {
	header
	DomainID    uint32   `json:"domain_id"`
	IGPRouterID string   `json:"igp_router_id"`
	RouterID    string   `json:"router_id"`
	ASN         uint32   `json:"asn"`
	Name        string   `json:"name"`
	AreaID      string   `json:"area_id"`
	ProtocolID  int      `json:"protocol_id"`
	MTID        mtList   `json:"mt_id_tlv"`
	SRAlgorithm []uint32 `json:"sr_algorithm"`
	NodeMSD     []struct {
		Type  uint32 `json:"msd_type"`
		Value uint32 `json:"msd_value"`
	} `json:"node_msd"`
	SRv6Capabilities *json.RawMessage `json:"srv6_capabilities_tlv"`
	FlexAlgo         []struct {
		Algorithm       uint32 `json:"flex_algo"`
		MetricType      uint32 `json:"metric_type"`
		CalculationType uint32 `json:"calculation_type"`
		Priority        uint32 `json:"priority"`
		SubTLV          struct {
			IncludeAny []uint32 `json:"include_any"`
			IncludeAll []uint32 `json:"include_all"`
			ExcludeAny []uint32 `json:"exclude_any"`
		} `json:"sub_tlv"`
	} `json:"flex_algo_definition"`
}

type sidStructure struct {
	LocatorBlockLength uint32 `json:"locator_block_length"`
	LocatorNodeLength  uint32 `json:"locator_node_length"`
	FunctionLength     uint32 `json:"function_length"`
	ArgumentLength     uint32 `json:"argument_length"`
}

type lsSID struct {
	header
	DomainID    uint32 `json:"domain_id"`
	IGPRouterID string `json:"igp_router_id"`
	ProtocolID  int    `json:"protocol_id"`
	SID         string `json:"srv6_sid"`
	MTID        mtList `json:"mt_id_tlv"`
	Behavior    struct {
		Algo     uint32 `json:"algo"`
		Behavior uint32 `json:"endpoint_behavior"`
	} `json:"srv6_endpoint_behavior"`
	Structure *sidStructure `json:"srv6_sid_structure"`
}

type lsLink struct {
	header
	DomainID    uint32 `json:"domain_id"`
	ProtocolID  int    `json:"protocol_id"`
	IGPRouterID string `json:"igp_router_id"`
	MTID        mtList `json:"mt_id_tlv"`

	LocalLinkID  *uint32 `json:"local_link_id"`
	RemoteLinkID *uint32 `json:"remote_link_id"`
	LocalIP      string  `json:"local_link_ip"`
	RemoteIP     string  `json:"remote_link_ip"`

	RemoteIGPRouterID string `json:"remote_igp_router_id"`

	IGPMetric  uint32   `json:"igp_metric"`
	MaxBWKbps  *uint64  `json:"max_link_bw_kbps"`
	Delay      *uint32  `json:"unidir_link_delay"`
	DelayMinMx []uint32 `json:"unidir_link_delay_min_max"`
	DelayVar   *uint32  `json:"unidir_delay_variation"`

	AdjacencySIDs []struct {
		SID uint32 `json:"sid"`
	} `json:"ls_adjacency_sid"`
	EndXSIDs []struct {
		Behavior  uint32 `json:"endpoint_behavior"`
		Algorithm uint32 `json:"algorithm"`
		Weight    uint32 `json:"weight"`
		SID       string `json:"sid"`
		Flags     struct {
			B bool `json:"b_flag"`
		} `json:"flags"`
		SubTLVs []struct {
			Type uint32 `json:"type"`
			sidStructure
		} `json:"sub_tlvs"`
	} `json:"srv6_endx_sid"`
	ASLA []asla `json:"app_spec_link_attr"`

	// BGP EPE links (protocol_id 7).
	BGPRouterID       string `json:"bgp_router_id"`
	BGPRemoteRouterID string `json:"bgp_remote_router_id"`
	LocalNodeASN      uint32 `json:"local_node_asn"`
	RemoteNodeASN     uint32 `json:"remote_node_asn"`
	PeerNodeSID       *struct {
		SID uint32 `json:"sid"`
	} `json:"peer_node_sid"`
}

type lsPrefix struct {
	header
	DomainID     uint32  `json:"domain_id"`
	IGPRouterID  string  `json:"igp_router_id"`
	ProtocolID   int     `json:"protocol_id"`
	Prefix       string  `json:"prefix"`
	PrefixLen    uint32  `json:"prefix_len"`
	PrefixMetric *uint32 `json:"prefix_metric"`
	SRv6Locator  *struct {
		Metric uint32 `json:"metric"`
	} `json:"srv6_locator"`
	Attrs struct {
		Flags struct {
			R bool `json:"r_flag"`
		} `json:"flags"`
		SIDs []struct {
			Algo uint32 `json:"algo"`
			SID  uint32 `json:"prefix_sid"`
		} `json:"ls_prefix_sid"`
		SourceRouterID string `json:"source_router_id"`
	} `json:"prefix_attr_tlvs"`
}

type peer struct {
	header
	LocalASN    uint32 `json:"local_asn"`
	RemoteASN   uint32 `json:"remote_asn"`
	LocalIP     string `json:"local_ip"`
	RemoteIP    string `json:"remote_ip"`
	LocalBGPID  string `json:"local_bgp_id"`
	RemoteBGPID string `json:"remote_bgp_id"`
}

// asla is one application-specific link attributes entry.
type asla struct {
	StdBitMask []byte   `json:"std_app_id_bit_mask"` // base64 in JSON
	UDBitMask  []byte   `json:"ud_app_id_bit_mask"`
	SubTLVs    []subTLV `json:"sub_tlvs"`
}

type subTLV struct {
	Type  uint32 `json:"sub_tlv_type"`
	Value []byte `json:"sub_tlv_value"`
}
