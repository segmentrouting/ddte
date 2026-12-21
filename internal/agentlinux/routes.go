// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package agentlinux

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Route is one path the host wants kept installed.
type Route struct {
	Name string
	// Exactly one of the three says where to: an address, a prefix, or a
	// service name the TE agent resolves.
	Address        netip.Addr
	Prefix         netip.Prefix
	Service        string
	IntentTemplate string
	// BandwidthBps is requested with the path; nil means none.
	BandwidthBps *uint64
	// Source is the declared source address the path is computed for; empty
	// means the session's first.
	Source    string
	Interface string
	Table     int
}

type routeSpec struct {
	Name           string  `yaml:"name"`
	Address        string  `yaml:"address"`
	Prefix         string  `yaml:"prefix"`
	Service        string  `yaml:"service"`
	IntentTemplate string  `yaml:"intent_template"`
	BandwidthBps   *uint64 `yaml:"bandwidth-bps"`
	Source         string  `yaml:"source"`
	Interface      string  `yaml:"interface"`
	Table          int     `yaml:"table"`
}

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

func parseAddr(s string) (netip.Addr, error) {
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("address %q: %w", s, err)
	}
	return a.Unmap(), nil
}

// LoadRoutes reads the route file. A file with any invalid route is refused
// whole, so a typo never leaves the host half configured. Routes that name no
// interface or table take the defaults.
//
// File format (YAML):
//
//	routes:
//	  - name: to-berlin
//	    address: fc00:0:107::1      # or prefix: 2001:db8::/32, or service: llm
//	    intent_template: low-latency
//	    interface: eth1             # optional; default-interface otherwise
//	    table: 254                  # optional
//	    bandwidth-bps: 1000000      # optional
//	    source: fc00:0:1::1         # optional; one of the declared sources
func LoadRoutes(path string, readFile func(string) ([]byte, error), defaultInterface string, defaultTable int) ([]Route, error) {
	b, err := readFile(path)
	if err != nil {
		return nil, fmt.Errorf("routes file: %w", err)
	}
	var f struct {
		Routes []routeSpec `yaml:"routes"`
	}
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if err := d.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("routes file: %w", err)
	}
	var out []Route
	seen := map[string]bool{}
	for i, s := range f.Routes {
		r, err := s.resolve(defaultInterface, defaultTable)
		if err != nil {
			return nil, fmt.Errorf("routes file: route %d (%q): %w", i+1, s.Name, err)
		}
		if seen[r.Name] {
			return nil, fmt.Errorf("routes file: name %q is used twice", r.Name)
		}
		seen[r.Name] = true
		out = append(out, r)
	}
	return out, nil
}

func (s routeSpec) resolve(defaultInterface string, defaultTable int) (Route, error) {
	r := Route{Name: s.Name, Service: s.Service, IntentTemplate: s.IntentTemplate, BandwidthBps: s.BandwidthBps, Source: s.Source,
		Interface: s.Interface, Table: s.Table}
	if !nameRE.MatchString(s.Name) {
		return r, errors.New("name must be lower case letters, digits, '-' or '_', starting with a letter or digit, up to 63 characters")
	}
	if s.IntentTemplate == "" {
		return r, errors.New("intent template is required")
	}
	n := 0
	if s.Address != "" {
		n++
		a, err := parseAddr(s.Address)
		if err != nil {
			return r, err
		}
		r.Address = a
	}
	if s.Prefix != "" {
		n++
		p, err := netip.ParsePrefix(s.Prefix)
		if err != nil {
			return r, fmt.Errorf("prefix %q: %w", s.Prefix, err)
		}
		r.Prefix = p.Masked()
		if r.Prefix.Bits() == 0 {
			return r, errors.New("a default route cannot be steered")
		}
	}
	if s.Service != "" {
		n++
		if len(s.Service) > 253 || strings.ContainsFunc(s.Service, func(c rune) bool { return c < 0x21 || c == 0x7f }) {
			return r, errors.New("service is not a valid name")
		}
	}
	if n != 1 {
		return r, errors.New("give exactly one of address, prefix and service")
	}
	if s.Source != "" {
		if _, err := parseAddr(s.Source); err != nil {
			return r, fmt.Errorf("source: %w", err)
		}
	}
	if r.Interface == "" {
		r.Interface = defaultInterface
	}
	if r.Interface == "" {
		return r, errors.New("no interface: set interface here or default-interface")
	}
	if r.Table == 0 {
		r.Table = defaultTable
	}
	if r.Table < 1 || r.Table > 252 && r.Table != mainTable {
		return r, fmt.Errorf("table %d is not a usable table", r.Table)
	}
	return r, nil
}
