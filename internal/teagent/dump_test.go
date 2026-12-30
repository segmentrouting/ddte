// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/segmentrouting/ddte/internal/datasettest"
	"github.com/segmentrouting/ddte/internal/topology/parity"
	"github.com/segmentrouting/ddte/pkg/graph"
)

func TestTheDumpIsPrivateCompleteAndLeavesOutTheEpoch(t *testing.T) {
	nt := datasettest.Load(t, "srv6-labs-22")
	g := graph.New()
	if err := g.Load(1, nt.Elements); err != nil {
		t.Fatal(err)
	}
	b := &TopologyBuilder{Graph: g, Epoch: NewEpoch(), Log: quiet}
	path := filepath.Join(t.TempDir(), "dump.json")
	if err := WriteDump(path, b); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("mode %v, %v: the dump must be readable by its owner alone", fi.Mode(), err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), b.Epoch.String()) {
		t.Error("the dump carries the agent's epoch")
	}
	els, err := parity.ReadElements(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := parity.Compare(els, g.Elements(), nil)
	if err != nil || !rep.Empty() || rep.Same != len(g.Elements()) || rep.Same == 0 {
		t.Errorf("the dump differs from the graph: %+v %v", rep, err)
	}
	// Written again over an existing file, it stays private and whole.
	if err := WriteDump(path, b); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".topology-dump-*"))
	if len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}
