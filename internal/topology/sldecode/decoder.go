// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sldecode

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology"
	"github.com/segmentrouting/ddte/internal/topology/normalize"
	"github.com/segmentrouting/ddte/internal/topology/sources"
	sl "github.com/segmentrouting/ddte/third_party/cisco-service-layer/gen/go"
)

// Source is the name this decoder puts on every change.
const Source = "slapi"

// Kind is the kind of source a router is: all Service Layer routers are of
// one kind, so between them the most recent change wins.
const Kind = "service layer"

// RouterConfig configures one router, which is one source.
type RouterConfig struct {
	Name string
	// Domain, if set, is the domain ID of every element from this router. By
	// default it comes from the BGP-LS identifier in each entry's instance ID.
	Domain *uint32
}

// Config configures a Decoder.
type Config struct {
	Log     *slog.Logger
	Routers []RouterConfig
	// HoldDown is how long a lost router keeps its elements. Zero means
	// sources.DefaultHoldDown.
	HoldDown time.Duration
	// Now is the clock for recency and the hold-down. The default is time.Now.
	Now func() time.Time
	// KeepLast keeps the elements of the last live router when it is lost, past
	// its hold-down, until some router is live again (see Frozen).
	KeepLast bool
}

// Decoder turns the Service Layer messages of several routers into normalized
// topology changes. It is not safe for concurrent use: the feed calls it from
// one goroutine.
type Decoder struct {
	norm    *normalize.Normalizer
	routers map[string]*router
}

type router struct {
	src    sources.Source
	domain *uint32
}

// New returns a Decoder with one source per configured router.
func New(cfg Config) (*Decoder, error) {
	if len(cfg.Routers) == 0 {
		return nil, errors.New("sldecode: no routers")
	}
	scs := make([]sources.SourceConfig, len(cfg.Routers))
	for i, r := range cfg.Routers {
		scs[i] = sources.SourceConfig{Name: r.Name, Kind: Kind}
	}
	norm, err := normalize.NewWithSources(normalize.Config{
		Log: cfg.Log, Source: Source, Now: cfg.Now, KeepLast: cfg.KeepLast,
		Kinds:   []sources.Kind{{Name: Kind, HoldDown: cfg.HoldDown}},
		Sources: scs,
	})
	if err != nil {
		return nil, fmt.Errorf("sldecode: %w", err)
	}
	d := &Decoder{norm: norm, routers: map[string]*router{}}
	for _, r := range cfg.Routers {
		src, _ := norm.SourceByName(r.Name)
		d.routers[r.Name] = &router{src: src, domain: r.Domain}
	}
	return d, nil
}

func (d *Decoder) router(name string) (*router, error) {
	r, ok := d.routers[name]
	if !ok {
		return nil, fmt.Errorf("sldecode: unknown router %q", name)
	}
	return r, nil
}

// Start says a router began a dump (its Start marker, or a new subscription):
// everything it holds is marked, and what it does not send again before End
// goes then.
func (d *Decoder) Start(router string) error {
	r, err := d.router(router)
	if err != nil {
		return err
	}
	d.norm.SourceStart(r.src)
	return nil
}

// End says a router finished a dump and returns the changes it makes.
func (d *Decoder) End(router string, at time.Time) ([]topology.Change, error) {
	return d.Apply(router, at, &sl.SLBgplsTopoNotifMsg{Event: &sl.SLBgplsTopoNotifMsg_End{End: &sl.SLBgplsTopoEndMarker{}}})
}

// Lost says a router's session dropped. Its elements stay for the hold-down;
// Advance removes them when it passes.
func (d *Decoder) Lost(router string) error {
	r, err := d.router(router)
	if err != nil {
		return err
	}
	d.norm.SourceLost(r.src)
	return nil
}

// Frozen reports whether the topology is held past a hold-down because no
// router is live, and since when. It needs Config.KeepLast.
func (d *Decoder) Frozen() (time.Time, bool) { return d.norm.Frozen() }

// Advance expires the hold-downs that have passed by the clock and returns the
// changes. The feed calls it from its own loop.
func (d *Decoder) Advance(at time.Time) []topology.Change {
	return d.norm.Advance(normalize.Stamp{At: at, Topic: topicOther})
}

// Apply applies messages received from a router, in order, as one batch: the
// elements are rebuilt once and the net change is returned, so a change that
// arrives as DELETE, UPDATE, DELETE is reported as what it ends as and never
// as the states in between. Start and End markers act as Start and End. An
// entry that cannot be read is counted and left out, and the others are still
// applied. A message with an error status ends the batch with an error, after
// the messages before it.
func (d *Decoder) Apply(router string, at time.Time, msgs ...*sl.SLBgplsTopoNotifMsg) ([]topology.Change, error) {
	r, err := d.router(router)
	if err != nil {
		return nil, err
	}
	d.norm.Begin()
	var applyErr error
loop:
	for _, m := range msgs {
		switch ev := m.GetEvent().(type) {
		case *sl.SLBgplsTopoNotifMsg_Start:
			d.norm.SourceStart(r.src)
		case *sl.SLBgplsTopoNotifMsg_End:
			if _, err := d.norm.SourceEnd(r.src, normalize.Stamp{At: at, Topic: topicOther}); err != nil {
				applyErr = err
				break loop
			}
		case *sl.SLBgplsTopoNotifMsg_Data:
			d.data(r, at, ev.Data)
		case *sl.SLBgplsTopoNotifMsg_ErrStatus:
			applyErr = fmt.Errorf("router %s reported status %v", router, ev.ErrStatus.GetStatus())
			break loop
		default:
			d.norm.Skip(topicOther, ReasonUnhandledData)
		}
	}
	return d.norm.End(), applyErr
}

func (d *Decoder) data(r *router, at time.Time, n *sl.SLBgplsTopoNotif) {
	for _, e := range n.GetEntries() {
		dec := entry(e, r.domain)
		st := normalize.Stamp{At: at, Topic: dec.topic}
		switch {
		case dec.skip != "":
			d.norm.Skip(dec.topic, dec.skip)
		case dec.err != nil:
			d.norm.Skip(dec.topic, normalize.ReasonRejected, "error", dec.err)
		default:
			// A record the normalizer finds invalid is counted like one the
			// decoder could not read, and the rest of the batch goes on.
			if _, err := d.norm.Apply(r.src, st, dec.mut); err != nil {
				d.norm.Skip(dec.topic, normalize.ReasonRejected, "error", err)
			}
		}
	}
}

// Elements returns the current normalized state, ordered by kind then key.
func (d *Decoder) Elements() []*topologypb.Element { return d.norm.Elements() }

// Counts returns how many entries were left out, keyed "topic/reason".
func (d *Decoder) Counts() map[string]uint64 { return d.norm.Counts() }

// State is where a router's source stands: up, lost or expired.
func (d *Decoder) State(router string) (sources.State, error) {
	r, err := d.router(router)
	if err != nil {
		return 0, err
	}
	return d.norm.SourceState(r.src), nil
}

// LastEnd is when a router last finished a dump, and false if it never has.
func (d *Decoder) LastEnd(router string) (time.Time, bool, error) {
	r, err := d.router(router)
	if err != nil {
		return time.Time{}, false, err
	}
	t, ok := d.norm.LastEnd(r.src)
	return t, ok, nil
}

// TrackerCounters returns the source tracker's counters: changes,
// disagreements between routers, entries swept and hold-downs expired.
func (d *Decoder) TrackerCounters() sources.Counters { return d.norm.TrackerCounters() }
