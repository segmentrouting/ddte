// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package normalize

import (
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

// BGP-LS protocol IDs (RFC 9552) the normalizer distinguishes. A decoder maps
// its source's protocol to these.
const (
	ProtoISISL1 = 1
	ProtoISISL2 = 2
	ProtoOSPFv2 = 3
	ProtoOSPFv3 = 6
	ProtoBGP    = 7
)

// MTMask keeps the 12-bit MT ID of the 16-bit field a source reports. The top
// bits are flags (the A flag marks an MT ID that does not name an MT of its
// own), so 16386 is MT 2 with the A flag.
const MTMask = 0x0FFF

// Record is a raw topology record as a decoder produced it, with its fields
// decoded. The types below implement it. A record names what it describes
// (its descriptor fields); the same record, given to Delete, withdraws it, and
// only the descriptor fields need to be set.
type Record interface{ isRecord() }

func (*Node) isRecord()    {}
func (*SID) isRecord()     {}
func (*Link) isRecord()    {}
func (*Prefix) isRecord()  {}
func (*EPELink) isRecord() {}
func (*Session) isRecord() {}

// FlexAlgo is a router's Flex-Algo definition.
type FlexAlgo struct {
	Algorithm, MetricType, CalculationType, Priority uint32
	IncludeAny, IncludeAll, ExcludeAny               []uint32
}

// Node is one IGP protocol's record of a router. A router in both IS-IS levels
// has one record per level; they are merged into one Node.
type Node struct {
	DomainID    uint32
	IGPRouterID string
	// Protocol is the BGP-LS protocol ID (ProtoISISL1 and the others).
	Protocol int
	RouterID string
	ASN      uint32
	Name     string
	AreaID   string
	// MTIDs are the MT IDs the router advertises. None means the base topology.
	MTIDs        []uint32
	SRAlgorithms []uint32
	// MaxSIDDepth is the node's maximum SID depth, if it reports one.
	MaxSIDDepth *uint32
	SRv6Capable bool
	FlexAlgos   []FlexAlgo
}

// SIDStructure is the structure of an SRv6 SID.
type SIDStructure struct {
	LocatorBlockLength, LocatorNodeLength, FunctionLength, ArgumentLength uint32
}

// SID is an SRv6 SID a router advertises. Only uN SIDs reach the Node.
type SID struct {
	DomainID    uint32
	IGPRouterID string
	Protocol    int
	SID         string
	// MTIDs may be empty on a withdrawal that does not name the MT.
	MTIDs     []uint32
	Algorithm uint32
	Behavior  uint32
	Structure *SIDStructure
}

// EndXSID is an End.X SID on a link.
type EndXSID struct {
	Behavior, Algorithm, Weight uint32
	SID                         string
	Backup                      bool
	Structure                   *SIDStructure
}

// ASLA is one application-specific link attributes entry.
type ASLA struct {
	Applications []topologypb.LinkApplication
	// UserDefined is the user-defined application bit mask, if any bit is set.
	UserDefined []byte
	AdminGroup  *uint32
	TEMetric    *uint32
	DelayMin    *uint32
	DelayMax    *uint32
	// ExtAdminGroup and SRLGs are lists of 32-bit words.
	ExtAdminGroup []uint32
	SRLGs         []uint32
}

// Link is one IGP protocol's record of one direction of a link. Interface IDs
// are optional; a source with none gives addresses. A withdrawal that carries
// neither IDs nor all of them is matched by nodes, MT and addresses.
type Link struct {
	DomainID          uint32
	Protocol          int
	IGPRouterID       string
	RemoteIGPRouterID string
	MTIDs             []uint32

	LocalLinkID, RemoteLinkID *uint32
	LocalIP, RemoteIP         string

	IGPMetric uint32
	// MaxBandwidthBps is in bits per second.
	MaxBandwidthBps *uint64
	// The delays are in microseconds; absent is nil, never zero.
	Delay, DelayMin, DelayMax, DelayVariation *uint32
	// DelayAnomalous is the A flag of the link's delay (RFC 8571): the router
	// says the delay is above its threshold. Only the Service Layer carries it
	// apart from the value, and the normalized Link has no field for it yet.
	DelayAnomalous bool

	AdjacencySIDs []uint32
	EndXSIDs      []EndXSID
	ASLA          []ASLA
}

// PrefixSID is a prefix SID of an advertisement.
type PrefixSID struct{ Algorithm, Index uint32 }

// Locator says a prefix is an SRv6 locator and carries the locator's metric.
type Locator struct{ Metric uint32 }

// Prefix is one IGP protocol's advertisement of a prefix by a router.
type Prefix struct {
	DomainID    uint32
	IGPRouterID string
	Protocol    int
	Prefix      string
	Length      uint32
	// Metric is nil when the advertisement reports none. A locator's metric is
	// then the locator's.
	Metric         *uint32
	Locator        *Locator
	ReAdvertised   bool
	SIDs           []PrefixSID
	SourceRouterID string
}

// EPELink is a BGP-LS egress peer engineering link: the BGP session between
// the local router and a peer, with the peer's SID.
type EPELink struct {
	LocalIP, RemoteIP              string
	BGPRouterID, BGPRemoteRouterID string
	LocalASN, RemoteASN            uint32
	PeerNodeSID                    *uint32
}

// Session is a BGP session some source reports, such as a BMP peer message.
// It and an EPELink for the same addresses merge into one peering link.
type Session struct {
	LocalIP, RemoteIP       string
	LocalASN, RemoteASN     uint32
	LocalBGPID, RemoteBGPID string
}

// Mutation is one change to a source's records: the record put, or withdrawn
// when Delete is true.
type Mutation struct {
	Record Record
	Delete bool
}
