// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package generator

// The structs below mirror the GoBMP fields of the messages the topology
// service reads, in GoBMP's field order, so a generated message is
// indistinguishable in shape from a recorded one. Only fields that
// the topology model uses are produced; SR-MPLS fields (SRGB, adjacency and
// prefix SIDs) are left out because the generated network is SRv6 only.

type header struct {
	Action     string `json:"action"`
	RouterHash string `json:"router_hash"`
	RouterIP   string `json:"router_ip"`
	DomainID   int    `json:"domain_id"`
	PeerHash   string `json:"peer_hash"`
	PeerIP     string `json:"peer_ip"`
	PeerType   int    `json:"peer_type"`
	PeerASN    uint32 `json:"peer_asn"`
	Timestamp  string `json:"timestamp"`
}

type trailer struct {
	InPost  bool `json:"is_adj_rib_in_post_policy"`
	OutPost bool `json:"is_adj_rib_out_post_policy"`
	LocRibF bool `json:"is_loc_rib_filtered"`
}

type mtNode struct {
	OFlag bool `json:"o_flag"`
	AFlag bool `json:"a_flag"`
	MT    int  `json:"mt_id"`
}

type mtLink struct {
	AFlag bool `json:"a_flag"`
	MT    int  `json:"mt_id"`
	OFlag bool `json:"o_flag"`
}

type nodeMsg struct {
	header
	IGPRouterID string     `json:"igp_router_id"`
	RouterID    string     `json:"router_id"`
	ASN         uint32     `json:"asn"`
	MT          []mtNode   `json:"mt_id_tlv"`
	AreaID      string     `json:"area_id"`
	Protocol    string     `json:"protocol"`
	ProtocolID  int        `json:"protocol_id"`
	Name        string     `json:"name"`
	SRAlgorithm []int      `json:"sr_algorithm"`
	SRv6Caps    srv6Caps   `json:"srv6_capabilities_tlv"`
	NodeMSD     []msd      `json:"node_msd"`
	FlexAlgo    []flexAlgo `json:"flex_algo_definition,omitempty"`
	trailer
}

type srv6Caps struct {
	OFlag bool `json:"o_flag"`
}

type msd struct {
	Type  int `json:"msd_type"`
	Value int `json:"msd_value"`
}

type flexAlgo struct {
	FlexAlgo    int        `json:"flex_algo"`
	MetricType  int        `json:"metric_type"`
	Calculation int        `json:"calculation_type"`
	Priority    int        `json:"priority"`
	SubTLV      flexSubTLV `json:"sub_tlv"`
}

type flexSubTLV struct {
	IncludeAny []int `json:"include_any,omitempty"`
}

type linkMsg struct {
	header
	IGPRouterID    string    `json:"igp_router_id"`
	RouterID       string    `json:"router_id"`
	Protocol       string    `json:"protocol"`
	ProtocolID     int       `json:"protocol_id"`
	AreaID         string    `json:"area_id"`
	Nexthop        string    `json:"nexthop"`
	MT             *mtLink   `json:"mt_id_tlv,omitempty"`
	LocalLinkID    int       `json:"local_link_id"`
	RemoteLinkID   int       `json:"remote_link_id"`
	LocalLinkIP    string    `json:"local_link_ip"`
	RemoteLinkIP   string    `json:"remote_link_ip"`
	IGPMetric      uint32    `json:"igp_metric"`
	MaxLinkBWKbps  *uint64   `json:"max_link_bw_kbps,omitempty"`
	RemoteNodeHash string    `json:"remote_node_hash"`
	LocalNodeHash  string    `json:"local_node_hash"`
	RemoteIGPID    string    `json:"remote_igp_router_id"`
	RemoteRouterID string    `json:"remote_router_id"`
	LocalNodeASN   uint32    `json:"local_node_asn"`
	RemoteNodeASN  uint32    `json:"remote_node_asn"`
	EndX           []endXSID `json:"srv6_endx_sid,omitempty"`
	ASLA           []asla    `json:"app_spec_link_attr,omitempty"`
	Delay          *uint32   `json:"unidir_link_delay,omitempty"`
	DelayMinMax    []uint32  `json:"unidir_link_delay_min_max,omitempty"`
	trailer
}

type endXSID struct {
	Behavior  int         `json:"endpoint_behavior"`
	Flags     endXFlags   `json:"flags"`
	Algorithm int         `json:"algorithm"`
	Weight    int         `json:"weight"`
	SID       string      `json:"sid"`
	SubTLVs   []sidStruct `json:"sub_tlvs"`
}

type endXFlags struct {
	B bool `json:"b_flag"`
	S bool `json:"s_flag"`
	P bool `json:"p_flag"`
}

type sidStruct struct {
	Type        int `json:"type"`
	Length      int `json:"length"`
	BlockLength int `json:"locator_block_length"`
	NodeLength  int `json:"locator_node_length"`
	FuncLength  int `json:"function_length"`
	ArgLength   int `json:"argument_length"`
}

type asla struct {
	SAIBMLength int       `json:"saibm_length"`
	UDAIBMLen   int       `json:"udaibm_length"`
	StdAppBits  string    `json:"std_app_id_bit_mask"`
	UDAppBits   string    `json:"ud_app_id_bit_mask"`
	SubTLVs     []aslaTLV `json:"sub_tlvs"`
}

type aslaTLV struct {
	Type  int    `json:"sub_tlv_type"`
	Value string `json:"sub_tlv_value"`
}

type prefixMsg struct {
	header
	IGPRouterID   string       `json:"igp_router_id"`
	ProtocolID    int          `json:"protocol_id"`
	Protocol      string       `json:"protocol"`
	AreaID        string       `json:"area_id"`
	Nexthop       string       `json:"nexthop"`
	LocalNodeHash string       `json:"local_node_hash"`
	MT            *mtLink      `json:"mt_id_tlv,omitempty"`
	Prefix        string       `json:"prefix"`
	PrefixLen     int          `json:"prefix_len"`
	PrefixMetric  *uint32      `json:"prefix_metric,omitempty"`
	Attr          prefixAttr   `json:"prefix_attr_tlvs"`
	Locator       *srv6Locator `json:"srv6_locator,omitempty"`
	trailer
}

type prefixAttr struct {
	Flags prefixFlags `json:"flags"`
}

type prefixFlags struct {
	N bool `json:"n_flag"`
	R bool `json:"r_flag"`
	X bool `json:"x_flag"`
}

type srv6Locator struct {
	Algo   int          `json:"algo"`
	Flags  locatorFlags `json:"flags"`
	Metric uint32       `json:"metric"`
}

type locatorFlags struct {
	D bool `json:"d_flag"`
}

type sidMsg struct {
	header
	IGPRouterID   string       `json:"igp_router_id"`
	LocalNodeASN  uint32       `json:"local_node_asn"`
	ProtocolID    int          `json:"protocol_id"`
	Protocol      string       `json:"protocol"`
	Nexthop       string       `json:"nexthop"`
	LocalNodeHash string       `json:"local_node_hash"`
	MT            *mtLink      `json:"mt_id_tlv"`
	IGPFlags      int          `json:"igp_flags"`
	SID           string       `json:"srv6_sid"`
	Behavior      sidBehavior  `json:"srv6_endpoint_behavior"`
	Structure     sidStructure `json:"srv6_sid_structure"`
	trailer
}

type sidBehavior struct {
	Algo     int `json:"algo"`
	Behavior int `json:"endpoint_behavior"`
	Flag     int `json:"flag"`
}

type sidStructure struct {
	ArgLength   int `json:"argument_length"`
	FuncLength  int `json:"function_length"`
	BlockLength int `json:"locator_block_length"`
	NodeLength  int `json:"locator_node_length"`
}
