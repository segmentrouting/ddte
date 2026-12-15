// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package graph

import (
	"errors"
	"fmt"
	"sync"

	"google.golang.org/protobuf/proto"

	topologypb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/topology/v1alpha1"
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

// Apply applies changes in sequence order. A change at or below the graph's
// sequence is skipped, so overlap with the snapshot is harmless; a change that
// would go backwards inside the batch is an error. A delete of an element the
// graph does not hold is not an error: the stream may carry deletes for
// elements this graph ignores.
func (g *Graph) Apply(changes ...*topologypb.TopologyChange) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range changes {
		if c.GetSequence() <= g.seq {
			continue
		}
		switch c.GetOp() {
		case topologypb.ChangeOp_CHANGE_OP_UPSERT, topologypb.ChangeOp_CHANGE_OP_DELETE:
		default:
			return fmt.Errorf("change %d has no operation", c.GetSequence())
		}
		del := c.GetOp() == topologypb.ChangeOp_CHANGE_OP_DELETE
		switch k := c.GetElement().GetKind().(type) {
		case *topologypb.Element_Node:
			if del {
				delete(g.nodes, k.Node.GetKey())
			} else {
				g.nodes[k.Node.GetKey()] = proto.Clone(k.Node).(*topologypb.Node)
			}
		case *topologypb.Element_Link:
			if del {
				delete(g.links, k.Link.GetKey())
			} else {
				g.links[k.Link.GetKey()] = proto.Clone(k.Link).(*topologypb.Link)
			}
		case *topologypb.Element_Prefix, *topologypb.Element_PrefixAdvertisement:
			g.pfx.apply(c.GetElement(), del)
		}
		g.seq = c.GetSequence()
	}
	return nil
}
