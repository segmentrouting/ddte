// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

// Package generator builds a GoBMP-format dataset, as the replay collector
// publishes it, from a network description: a containerlab topology file or a
// synthetic ring or grid, plus a parameters file for algorithms, delays and
// operator attributes. The dataset it writes looks like what a router fleet
// running IS-IS with SRv6 would send through GoBMP, so the topology service
// cannot tell it from a recorded one.
package generator

import (
	"bytes"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Topology is the part of a network description the generator uses: router
// names and the point-to-point links between them. Node kinds, images and
// startup configs are ignored, so the same generator serves XRd, FRR and
// Linux topologies.
type Topology struct {
	Name  string
	Nodes []string // routers, sorted
	Links []Link   // router to router, in the order the topology file lists them
	// Hosts are the nodes labelled dsdn.role: host. A host is not part of the
	// IGP: it hangs off one router by one link, and the router advertises the
	// host's network as a stub prefix.
	Hosts []HostLink
}

// RoleLabel is the node label that marks a host. Every other node is a router.
const (
	RoleLabel = "dsdn.role"
	RoleHost  = "host"
)

// HostLink is a host and the one router link it hangs off.
type HostLink struct {
	Host, HostIf, Router, RouterIf string
}

// Link joins two interfaces. A and B are node names.
type Link struct {
	A, AIf, B, BIf string
}

// LoadContainerlab reads a containerlab topology file. Only links of the form
// `endpoints: ["node:if", "node:if"]` between declared nodes are supported;
// anything else is an error, because silently dropping a link would produce a
// dataset for a different network. A node labelled `dsdn.role: host` is a
// host: it is not a router, and its single link is recorded in Hosts.
func LoadContainerlab(path string) (*Topology, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f struct {
		Name     string `yaml:"name"`
		Topology struct {
			Nodes map[string]struct {
				Labels map[string]string `yaml:"labels"`
			} `yaml:"nodes"`
			Links []struct {
				Endpoints []string `yaml:"endpoints"`
			} `yaml:"links"`
		} `yaml:"topology"`
	}
	if err := yaml.NewDecoder(bytes.NewReader(b)).Decode(&f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	t := &Topology{Name: f.Name}
	isHost := map[string]bool{}
	for n, node := range f.Topology.Nodes {
		if node.Labels[RoleLabel] == RoleHost {
			isHost[n] = true
			continue
		}
		t.Nodes = append(t.Nodes, n)
	}
	sort.Strings(t.Nodes)
	for i, l := range f.Topology.Links {
		if len(l.Endpoints) != 2 {
			return nil, fmt.Errorf("%s: link %d has %d endpoints; only point-to-point links with endpoints are supported", path, i, len(l.Endpoints))
		}
		var ends [2][2]string
		for j, e := range l.Endpoints {
			node, ifc, ok := strings.Cut(e, ":")
			if _, declared := f.Topology.Nodes[node]; !ok || !declared || ifc == "" {
				return nil, fmt.Errorf("%s: link %d endpoint %q is not <declared node>:<interface>", path, i, e)
			}
			ends[j] = [2]string{node, ifc}
		}
		l := Link{ends[0][0], ends[0][1], ends[1][0], ends[1][1]}
		switch {
		case isHost[l.A] && isHost[l.B]:
			return nil, fmt.Errorf("%s: link %d joins two hosts, %s and %s", path, i, l.A, l.B)
		case isHost[l.A]:
			t.Hosts = append(t.Hosts, HostLink{Host: l.A, HostIf: l.AIf, Router: l.B, RouterIf: l.BIf})
		case isHost[l.B]:
			t.Hosts = append(t.Hosts, HostLink{Host: l.B, HostIf: l.BIf, Router: l.A, RouterIf: l.AIf})
		default:
			t.Links = append(t.Links, l)
		}
	}
	linked := map[string]bool{}
	for _, h := range t.Hosts {
		linked[h.Host] = true
	}
	for h := range isHost {
		if !linked[h] {
			return nil, fmt.Errorf("%s: host %s has no link", path, h)
		}
	}
	return t, t.validate()
}

// Ring returns n routers r001, r002, ... joined in a ring.
func Ring(n int) (*Topology, error) {
	if n < 3 {
		return nil, fmt.Errorf("a ring needs at least 3 routers, got %d", n)
	}
	t := &Topology{Name: "ring-" + strconv.Itoa(n)}
	for i := 1; i <= n; i++ {
		t.Nodes = append(t.Nodes, synthName(i, n))
	}
	for i := 1; i <= n; i++ {
		j := i%n + 1
		t.Links = append(t.Links, Link{synthName(i, n), "eth2", synthName(j, n), "eth1"})
	}
	return t, t.validate()
}

// Grid returns rows x cols routers, each joined to its right and lower
// neighbour.
func Grid(rows, cols int) (*Topology, error) {
	if rows < 1 || cols < 1 || rows*cols < 2 {
		return nil, fmt.Errorf("a grid needs at least 2 routers, got %dx%d", rows, cols)
	}
	n := rows * cols
	t := &Topology{Name: fmt.Sprintf("grid-%dx%d", rows, cols)}
	at := func(r, c int) string { return synthName(r*cols+c+1, n) }
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			t.Nodes = append(t.Nodes, at(r, c))
			if c+1 < cols {
				t.Links = append(t.Links, Link{at(r, c), "eth-right", at(r, c+1), "eth-left"})
			}
			if r+1 < rows {
				t.Links = append(t.Links, Link{at(r, c), "eth-down", at(r+1, c), "eth-up"})
			}
		}
	}
	return t, t.validate()
}

// synthName zero-pads so that names sort in numeric order.
func synthName(i, n int) string {
	return fmt.Sprintf("r%0*d", len(strconv.Itoa(n)), i)
}

func (t *Topology) validate() error {
	if len(t.Nodes) == 0 {
		return fmt.Errorf("topology has no nodes")
	}
	seen := map[string]bool{}
	for _, l := range t.Links {
		if l.A == l.B {
			return fmt.Errorf("link %s:%s - %s:%s joins a node to itself", l.A, l.AIf, l.B, l.BIf)
		}
		for _, e := range []string{l.A + ":" + l.AIf, l.B + ":" + l.BIf} {
			if seen[e] {
				return fmt.Errorf("interface %s is used by two links", e)
			}
			seen[e] = true
		}
	}
	routers := map[string]bool{}
	for _, n := range t.Nodes {
		routers[n] = true
	}
	hosts := map[string]bool{}
	for _, h := range t.Hosts {
		if !routers[h.Router] {
			return fmt.Errorf("host %s hangs off %s, which is not a router", h.Host, h.Router)
		}
		if hosts[h.Host] {
			return fmt.Errorf("host %s has more than one link; a host hangs off one router by one link", h.Host)
		}
		hosts[h.Host] = true
		if seen[h.Router+":"+h.RouterIf] {
			return fmt.Errorf("interface %s:%s is used by two links", h.Router, h.RouterIf)
		}
		seen[h.Router+":"+h.RouterIf] = true
	}
	return nil
}
