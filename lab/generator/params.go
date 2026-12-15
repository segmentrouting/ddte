// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package generator

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Params describe what a topology file cannot: algorithms, link metrics and
// delays, and operator-visible attributes. Every field is optional.
//
// Affinity values and include_any values are bit masks, as in the
// srv6-labs-22 data: a link with affinity 6 matches a Flex-Algo whose
// include_any holds 2 or 4.
type Params struct {
	// Dataset names the dataset in its manifest. Default: the topology's name.
	Dataset string `yaml:"dataset"`
	// ASN of every router. Default 100000.
	ASN uint32 `yaml:"asn"`
	// IsisArea is the IS-IS area of every router. Default "49.0001".
	IsisArea string `yaml:"isis_area"`
	// Timestamp of the first message; later ones follow a microsecond apart,
	// so output does not depend on when it was generated.
	// Default 2026-01-01T00:00:00Z.
	Timestamp time.Time `yaml:"timestamp"`
	// SIDBlock is the first 16 bits of every SRv6 SID, in hex. Default "fc00".
	SIDBlock string `yaml:"sid_block"`
	// MSD is the node MSD advertised by every router. Default 10.
	MSD int `yaml:"msd"`
	// Algorithms are the Flex-Algo definitions. Algorithm 0 always exists. The
	// n-th definition's SIDs sit in block <sid_block>:<n>::/32; algorithm 0 is
	// block 0.
	Algorithms []Algorithm `yaml:"algorithms"`
	// Defaults apply to every link that does not override them.
	Defaults LinkParams `yaml:"defaults"`
	// Links override Defaults for the links they name.
	Links []LinkOverride `yaml:"links"`
	// Stubs give each host of the topology its network. The router the host
	// hangs off advertises the prefix, takes its first address and gives the
	// host the second.
	Stubs []Stub `yaml:"stubs"`
}

// Stub is the network of one host.
type Stub struct {
	Host   string `yaml:"host"`
	Prefix string `yaml:"prefix"`
}

// Algorithm is one Flex-Algo definition.
type Algorithm struct {
	ID          int   `yaml:"id"`
	MetricType  int   `yaml:"metric_type"`
	IncludeAny  []int `yaml:"include_any"`
	Priority    int   `yaml:"priority"`
	Calculation int   `yaml:"calculation_type"`
}

// LinkParams are a link's measured and operator values. A nil value means the
// link has none: an absent delay is not advertised, never advertised as zero.
type LinkParams struct {
	Metric       *uint32 `yaml:"metric"`
	DelayUS      *uint32 `yaml:"delay_us"`
	NoDelay      bool    `yaml:"no_delay"`
	BandwidthBPS *uint64 `yaml:"bandwidth_bps"`
	Affinity     uint32  `yaml:"affinity"`
}

// LinkOverride changes one link. Endpoints are two "node" or "node:interface"
// strings, in either order; "node" alone must match exactly one link, so use
// the interface form to pick one of several parallel links.
type LinkOverride struct {
	Endpoints  [2]string `yaml:"endpoints"`
	LinkParams `yaml:",inline"`
}

// LoadParams reads a parameters file. An empty path gives the defaults.
func LoadParams(path string) (*Params, error) {
	p := &Params{}
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		dec := yaml.NewDecoder(bytes.NewReader(b))
		dec.KnownFields(true)
		if err := dec.Decode(p); err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	p.applyDefaults()
	return p, p.validate()
}

func (p *Params) applyDefaults() {
	if p.ASN == 0 {
		p.ASN = 100000
	}
	if p.IsisArea == "" {
		p.IsisArea = "49.0001"
	}
	if p.Timestamp.IsZero() {
		p.Timestamp = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if p.SIDBlock == "" {
		p.SIDBlock = "fc00"
	}
	if p.MSD == 0 {
		p.MSD = 10
	}
	if p.Defaults.Metric == nil {
		m := uint32(10)
		p.Defaults.Metric = &m
	}
	if p.Defaults.BandwidthBPS == nil {
		b := uint64(1_000_000_000)
		p.Defaults.BandwidthBPS = &b
	}
	for i := range p.Algorithms {
		if p.Algorithms[i].Priority == 0 {
			p.Algorithms[i].Priority = 128
		}
	}
}

func (p *Params) validate() error {
	seen := map[int]bool{0: true}
	for _, a := range p.Algorithms {
		if a.ID < 128 || a.ID > 255 {
			return fmt.Errorf("algorithm %d: Flex-Algo ids are 128 to 255", a.ID)
		}
		if seen[a.ID] {
			return fmt.Errorf("algorithm %d is defined twice", a.ID)
		}
		seen[a.ID] = true
	}
	seenStub := map[string]bool{}
	for i, st := range p.Stubs {
		pfx, err := netip.ParsePrefix(st.Prefix)
		if err != nil || !pfx.Addr().Is6() || pfx.Bits() > 126 || pfx.Masked() != pfx {
			return fmt.Errorf("stubs[%d]: %q is not an IPv6 network prefix of at most /126", i, st.Prefix)
		}
		if seenStub[st.Host] {
			return fmt.Errorf("stubs[%d]: host %q has two networks", i, st.Host)
		}
		seenStub[st.Host] = true
	}
	if len(p.Algorithms) > 0xfff {
		return errors.New("too many algorithms")
	}
	if len(p.SIDBlock) == 0 || len(p.SIDBlock) > 4 || strings.Trim(p.SIDBlock, "0123456789abcdefABCDEF") != "" {
		return fmt.Errorf("sid_block %q is not up to four hex digits", p.SIDBlock)
	}
	check := func(where string, l LinkParams) error {
		if l.NoDelay && l.DelayUS != nil {
			return fmt.Errorf("%s: no_delay and delay_us are both set", where)
		}
		if l.BandwidthBPS != nil && *l.BandwidthBPS%1000 != 0 {
			return fmt.Errorf("%s: bandwidth_bps %d is not a whole number of kbps, the unit GoBMP carries", where, *l.BandwidthBPS)
		}
		return nil
	}
	if err := check("defaults", p.Defaults); err != nil {
		return err
	}
	for i, o := range p.Links {
		if err := check(fmt.Sprintf("links[%d]", i), o.LinkParams); err != nil {
			return err
		}
	}
	return nil
}

// algorithms lists algorithm ids in block order, algorithm 0 first.
func (p *Params) algorithms() []int {
	ids := []int{0}
	for _, a := range p.Algorithms {
		ids = append(ids, a.ID)
	}
	return ids
}

// linkParams resolves the effective values for every link in t, in link
// order, and fails on an override that matches no link or more than one.
func (p *Params) linkParams(t *Topology) ([]LinkParams, error) {
	out := make([]LinkParams, len(t.Links))
	for i := range out {
		out[i] = p.Defaults
	}
	for oi, o := range p.Links {
		match := -1
		for i, l := range t.Links {
			if !endpointsMatch(o.Endpoints, l) {
				continue
			}
			if match >= 0 {
				return nil, fmt.Errorf("links[%d] %v matches more than one link; name the interfaces as node:interface", oi, o.Endpoints)
			}
			match = i
		}
		if match < 0 {
			return nil, fmt.Errorf("links[%d] %v matches no link in the topology", oi, o.Endpoints)
		}
		m := &out[match]
		if o.Metric != nil {
			m.Metric = o.Metric
		}
		if o.DelayUS != nil || o.NoDelay {
			m.DelayUS, m.NoDelay = o.DelayUS, o.NoDelay
		}
		if o.BandwidthBPS != nil {
			m.BandwidthBPS = o.BandwidthBPS
		}
		if o.Affinity != 0 {
			m.Affinity = o.Affinity
		}
	}
	return out, nil
}

func endpointsMatch(want [2]string, l Link) bool {
	has := func(spec, node, ifc string) bool { return spec == node || spec == node+":"+ifc }
	return (has(want[0], l.A, l.AIf) && has(want[1], l.B, l.BIf)) ||
		(has(want[1], l.A, l.AIf) && has(want[0], l.B, l.BIf))
}
