// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package graph

import (
	"errors"
	"fmt"
	"sort"
	"sync"

	"google.golang.org/protobuf/proto"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

// Graph is the IGP part of the network as the topology service last described
// it. It is safe for concurrent use: readers take a consistent view with
// Topology, and one writer applies the service's changes in order.
type Graph struct {
	mu    sync.RWMutex
	seq   uint64
	nodes map[string]*topologypb.Node
	links map[string]*topologypb.Link
	pfx   prefixes
}

// New returns an empty Graph.
func New() *Graph {
	return &Graph{nodes: map[string]*topologypb.Node{}, links: map[string]*topologypb.Link{}, pfx: newPrefixes()}
}

// Sequence is the sequence of the last snapshot or change applied.
func (g *Graph) Sequence() uint64 {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.seq
}

// Load replaces the graph with a snapshot taken at sequence seq. Elements other
// than IGP nodes and links and the IGP prefixes are ignored: BGP nodes and
// peering links do not take part in path computation inside the IGP.
func (g *Graph) Load(seq uint64, elements []*topologypb.Element) error {
	nodes := map[string]*topologypb.Node{}
	links := map[string]*topologypb.Link{}
	pfx := newPrefixes()
	for _, e := range elements {
		switch k := e.GetKind().(type) {
		case *topologypb.Element_Node:
			if k.Node.GetKey() == "" {
				return errors.New("snapshot has a node without a key")
			}
			nodes[k.Node.Key] = proto.Clone(k.Node).(*topologypb.Node)
		case *topologypb.Element_Link:
			if k.Link.GetKey() == "" {
				return errors.New("snapshot has a link without a key")
			}
			links[k.Link.Key] = proto.Clone(k.Link).(*topologypb.Link)
		case *topologypb.Element_Prefix, *topologypb.Element_PrefixAdvertisement:
			pfx.apply(e, false)
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.seq, g.nodes, g.links, g.pfx = seq, nodes, links, pfx
	return nil
}

// Delta says what a batch of changes did to the graph, so a consumer can
// recompute only what the batch could have touched.
type Delta struct {
	// Sequence is the graph's sequence after the batch.
	Sequence uint64
	// Added, Modified and Removed are the keys of the nodes and links the batch
	// added, changed (an upsert whose content differs) and removed. A link
	// whose reverse direction the batch removed is in Removed too, though the
	// graph still holds it: no computation uses it any more. An upsert
	// of identical content, or a delete of an element the graph did not hold,
	// is in none of them.
	Added, Modified, Removed []string
	// Prefixes is true if any prefix or advertisement changed. The graph does
	// not tell which: destination resolution is what depends on them.
	Prefixes bool
}

// Empty reports whether the batch changed nothing a computation can see.
func (d Delta) Empty() bool {
	return len(d.Added) == 0 && len(d.Modified) == 0 && len(d.Removed) == 0 && !d.Prefixes
}

// Apply applies changes in sequence order. A change at or below the graph's
// sequence is skipped, so overlap with the snapshot is harmless; a change that
// would go backwards inside the batch is an error. A delete of an element the
// graph does not hold is not an error: the stream may carry deletes for
// elements this graph ignores.
func (g *Graph) Apply(changes ...*topologypb.TopologyChange) error {
	_, err := g.ApplyDelta(changes...)
	return err
}

// ApplyDelta is Apply, and also reports what the changes did.
func (g *Graph) ApplyDelta(changes ...*topologypb.TopologyChange) (Delta, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var d Delta
	for _, c := range changes {
		if c.GetSequence() <= g.seq {
			continue
		}
		switch c.GetOp() {
		case topologypb.ChangeOp_CHANGE_OP_UPSERT, topologypb.ChangeOp_CHANGE_OP_DELETE:
		default:
			d.Sequence = g.seq
			return d, fmt.Errorf("change %d has no operation", c.GetSequence())
		}
		del := c.GetOp() == topologypb.ChangeOp_CHANGE_OP_DELETE
		switch k := c.GetElement().GetKind().(type) {
		case *topologypb.Element_Node:
			note(&d, g.nodes, k.Node.GetKey(), k.Node, del)
		case *topologypb.Element_Link:
			if old := g.links[k.Link.GetKey()]; del && old != nil {
				// The reverse direction stops being usable with this one.
				if r := g.reverseOf(old); r != nil {
					d.Removed = append(d.Removed, r.Key)
				}
			}
			note(&d, g.links, k.Link.GetKey(), k.Link, del)
		case *topologypb.Element_Prefix, *topologypb.Element_PrefixAdvertisement:
			g.pfx.apply(c.GetElement(), del)
			d.Prefixes = true
		}
		g.seq = c.GetSequence()
	}
	d.Sequence = g.seq
	d.Removed = unique(d.Removed)
	return d, nil
}

// unique drops repeated keys, keeping the first of each in order. A batch that
// withdraws both directions of a link names each of them twice otherwise.
func unique(keys []string) []string {
	if len(keys) < 2 {
		return keys
	}
	seen := make(map[string]bool, len(keys))
	out := keys[:0]
	for _, k := range keys {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

// note applies one node or link change to m and records it in d.
func note[T proto.Message](d *Delta, m map[string]T, key string, v T, del bool) {
	old, had := m[key]
	switch {
	case del && had:
		delete(m, key)
		d.Removed = append(d.Removed, key)
	case del:
	case !had:
		m[key] = proto.Clone(v).(T)
		d.Added = append(d.Added, key)
	case !proto.Equal(old, v):
		m[key] = proto.Clone(v).(T)
		d.Modified = append(d.Modified, key)
	}
}

// reverseOf scans for the other direction of l. Deletes of links are rare
// enough that an index is not worth keeping.
func (g *Graph) reverseOf(l *topologypb.Link) *topologypb.Link {
	for _, r := range g.links {
		if r.MtId == l.MtId && r.LocalNodeKey == l.RemoteNodeKey && r.RemoteNodeKey == l.LocalNodeKey && reverses(l, r) {
			return r
		}
	}
	return nil
}

// Elements returns what the graph holds as elements: the IGP nodes, links,
// prefixes and prefix advertisements, sorted by kind and key, each a copy. It is
// what a snapshot would carry, which is how a dump of the agent's graph can be
// compared with the platform's.
func (g *Graph) Elements() []*topologypb.Element {
	g.mu.RLock()
	defer g.mu.RUnlock()
	var out []*topologypb.Element
	for _, k := range sortedKeys(g.nodes) {
		out = append(out, &topologypb.Element{Kind: &topologypb.Element_Node{Node: proto.Clone(g.nodes[k]).(*topologypb.Node)}})
	}
	for _, k := range sortedKeys(g.links) {
		out = append(out, &topologypb.Element{Kind: &topologypb.Element_Link{Link: proto.Clone(g.links[k]).(*topologypb.Link)}})
	}
	for _, k := range sortedKeys(g.pfx.byKey) {
		out = append(out, &topologypb.Element{Kind: &topologypb.Element_Prefix{Prefix: proto.Clone(g.pfx.byKey[k]).(*topologypb.Prefix)}})
	}
	for _, k := range sortedKeys(g.pfx.ads) {
		out = append(out, &topologypb.Element{Kind: &topologypb.Element_PrefixAdvertisement{PrefixAdvertisement: proto.Clone(g.pfx.ads[k]).(*topologypb.PrefixAdvertisement)}})
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
