// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/segmentrouting/ddte/internal/teagent/slfeed"
)

// Status is what the builder reports about the agent's topology: the metrics
// per agent. They are plain in-process values until the agent exports metrics
// (roadmap item 13); the topology dump carries them.
type Status struct {
	// Feed is the active feed's name, or "" for none.
	Feed string
	// Ready is true once a feed has delivered a snapshot, and while the
	// topology is not frozen.
	Ready bool
	// Frozen says why the topology is held and not followed, or is empty.
	Frozen string
	// Epoch and Sequence are what the agent stamps on its answers.
	Epoch    string
	Sequence uint64
	// ServiceLayer is the Service Layer feed's status, when it is the active feed.
	ServiceLayer *slfeed.Status
}

// Status returns the builder's status.
func (b *TopologyBuilder) Status() Status {
	b.init()
	frozen := b.Frozen()
	st := Status{Feed: b.Active(), Ready: isClosed(b.ready) && frozen == "", Frozen: frozen, Epoch: b.Epoch.String(), Sequence: b.Graph.Sequence()}
	b.mu.Lock()
	var f any
	if b.active >= 0 {
		f = b.Feeds[b.active]
	}
	b.mu.Unlock()
	if sf, ok := f.(*slfeed.Feed); ok {
		s := sf.Status()
		st.ServiceLayer = &s
	}
	return st
}

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// WriteDump writes the agent's topology as JSON to path, readable by its owner
// alone: the feed, the sequence, the Service Layer routers' state if that is
// the feed, and the elements the graph holds (IGP nodes, links, prefixes and
// advertisements) in the form `ddtectl topology show -o json` prints them, so
// lab/tools/topocompare can compare the two. The epoch is left out: it is not
// for anyone but the clients the agent answers.
func WriteDump(path string, b *TopologyBuilder) error {
	st := b.Status()
	els := make([]json.RawMessage, 0)
	for _, e := range b.Graph.Elements() {
		raw, err := protojson.Marshal(e)
		if err != nil {
			return err
		}
		els = append(els, raw)
	}
	doc := struct {
		Feed         string            `json:"feed"`
		Ready        bool              `json:"ready"`
		Frozen       string            `json:"frozen,omitempty"`
		Sequence     uint64            `json:"sequence"`
		ServiceLayer *slfeed.Status    `json:"serviceLayer,omitempty"`
		Elements     []json.RawMessage `json:"elements"`
	}{st.Feed, st.Ready, st.Frozen, st.Sequence, st.ServiceLayer, els}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	// Written whole to a private file and renamed, so a reader never sees half
	// of it and the file is never readable by anyone else.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".topology-dump-*")
	if err != nil {
		return fmt.Errorf("topology dump: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("topology dump: %w", err)
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("topology dump: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("topology dump: %w", err)
	}
	return os.Rename(tmp.Name(), path)
}

func dumpAndLog(path string, b *TopologyBuilder, log *slog.Logger) {
	if err := WriteDump(path, b); err != nil {
		log.Error("the topology dump failed", "error", err)
		return
	}
	log.Info("wrote the topology dump", "path", path)
}
