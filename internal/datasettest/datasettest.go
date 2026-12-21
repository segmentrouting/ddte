// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package datasettest loads a committed dataset into the in-memory graph, the
// way the topology service would, for tests of the computation library.
package datasettest

import (
	"path/filepath"
	"testing"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/dataset"
	"github.com/segmentrouting/ddte/internal/topology"
	"github.com/segmentrouting/ddte/internal/topology/gobmp"
	"github.com/segmentrouting/ddte/pkg/graph"
)

// Net is a dataset loaded into a graph.
type Net struct {
	Graph *graph.Graph
	// Elements are the normalized elements the graph was loaded from.
	Elements []*topologypb.Element
	// NodeKey maps a router's name, as the TE scenarios use it, to its key.
	NodeKey map[string]string
	// Dir is the dataset's directory.
	Dir string
}

// Dir returns the directory of a dataset, relative to a package two levels
// below the repository root (such as pkg/graph).
func Dir(name string) string {
	return filepath.Join("..", "..", "lab", "datasets", name)
}

// Load reads dataset name's GoBMP messages through the GoBMP adapter and loads
// the result into a graph. Call it from a test in a package two levels below
// the repository root.
func Load(t testing.TB, name string) *Net {
	t.Helper()
	dir := Dir(name)
	n := gobmp.New(nil)
	var msgs []topology.Message
	for _, tp := range dataset.Topics() {
		err := dataset.EachMessage(filepath.Join(dir, "gobmp", dataset.FileName(tp.Name)), func(b []byte) error {
			msgs = append(msgs, topology.Message{Topic: tp.Name, Payload: append([]byte(nil), b...)})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := n.ApplyBatch(msgs); err != nil {
		t.Fatal(err)
	}
	net := &Net{Graph: graph.New(), Elements: n.Elements(), NodeKey: map[string]string{}, Dir: dir}
	if err := net.Graph.Load(1, net.Elements); err != nil {
		t.Fatal(err)
	}
	for _, e := range net.Elements {
		if nd := e.GetNode(); nd != nil {
			net.NodeKey[nd.Name] = nd.Key
		}
	}
	return net
}
