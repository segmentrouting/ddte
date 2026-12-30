// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package gobmp

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/segmentrouting/ddte/internal/topology"
	"github.com/segmentrouting/ddte/internal/topology/normalize"
	"github.com/segmentrouting/ddte/internal/topology/sources"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

// Source is the name this adapter puts on every change.
const Source = "gobmp"

// BGP-LS protocol ID of a BGP record, which GoBMP uses for EPE links.
const protoBGP = normalize.ProtoBGP

// Normalizer implements topology.Adapter for GoBMP messages. It decodes each
// message into the records of internal/topology/normalize and hands them to a
// normalize.Normalizer as the one source of the platform's GoBMP feed. Every
// message, from every BMP router and peer, goes to that source, which never
// sends a Start or an End.
type Normalizer struct {
	norm *normalize.Normalizer
	src  sources.Source

	// sessions remembers, for each BGP session a peer message reported, the BMP
	// router that reported it and the remote address, because a peer-down
	// message names only those two and the normalizer's sessions are keyed by
	// both addresses.
	sessions map[string]sessionRef
}

type sessionRef struct {
	routerIP, remoteIP string
	session            *normalize.Session
}

// New returns an empty Normalizer. A nil logger discards logs.
func New(log *slog.Logger) *Normalizer {
	norm := normalize.New(log, Source)
	return &Normalizer{norm: norm, src: norm.Source(), sessions: map[string]sessionRef{}}
}

var _ topology.Adapter = (*Normalizer)(nil)

// Counts returns how many messages were left out, keyed "topic/reason": ones
// the adapter ignores by design, ones it rejects as malformed, and deletes it
// could not match to exactly one stored record. The Normalizer is otherwise
// used from one goroutine; this is safe to call from another.
func (n *Normalizer) Counts() map[string]uint64 { return n.norm.Counts() }

// Elements returns the current normalized state, ordered by kind then key.
func (n *Normalizer) Elements() []*topologypb.Element { return n.norm.Elements() }

// Begin starts a batch; see normalize.Normalizer.Begin.
func (n *Normalizer) Begin() { n.norm.Begin() }

// End returns the net change since Begin and ends the batch.
func (n *Normalizer) End() []topology.Change { return n.norm.End() }

// ApplyBatch applies the messages and returns the net change against the state
// before the batch, with the observation time of the last message.
func (n *Normalizer) ApplyBatch(msgs []topology.Message) ([]topology.Change, error) {
	n.Begin()
	var applyErr error
	for i, m := range msgs {
		if _, err := n.Apply(m); err != nil {
			applyErr = fmt.Errorf("message %d: %w", i, err)
			break
		}
	}
	return n.End(), applyErr
}

// Apply processes one GoBMP message. Topics the adapter does not handle yet
// (unicast and VPN prefixes) are ignored without error, and counted.
func (n *Normalizer) Apply(m topology.Message) ([]topology.Change, error) {
	var (
		ch  []topology.Change
		err error
	)
	switch m.Topic {
	case "ls_node":
		ch, err = decode(m, func(r *lsNode, st normalize.Stamp) ([]topology.Change, error) {
			return n.put(st, r.deleted(), r.record())
		})
	case "ls_srv6_sid":
		ch, err = decode(m, func(r *lsSID, st normalize.Stamp) ([]topology.Change, error) {
			return n.put(st, r.deleted(), r.record())
		})
	case "ls_link":
		ch, err = decode(m, func(r *lsLink, st normalize.Stamp) ([]topology.Change, error) {
			if r.ProtocolID == protoBGP {
				return n.put(st, r.deleted(), r.epe()) // an EPE link, not an IGP adjacency
			}
			return n.put(st, r.deleted(), r.record())
		})
	case "ls_prefix":
		ch, err = decode(m, func(r *lsPrefix, st normalize.Stamp) ([]topology.Change, error) {
			return n.put(st, r.deleted(), r.record())
		})
	case "peer":
		ch, err = decode(m, n.peer)
	default:
		n.norm.Skip(m.Topic, normalize.ReasonUnhandledTopic)
		return nil, nil
	}
	if err != nil {
		n.norm.Skip(m.Topic, normalize.ReasonRejected, "error", err)
		return nil, fmt.Errorf("%s: %w", m.Topic, err)
	}
	return ch, nil
}

func (n *Normalizer) put(st normalize.Stamp, del bool, r normalize.Record) ([]topology.Change, error) {
	return n.norm.Apply(n.src, st, normalize.Mutation{Record: r, Delete: del})
}

// peer handles a BMP peer message: a session that came up or was reported, one
// withdrawn, or one that went down.
func (n *Normalizer) peer(r *peer, st normalize.Stamp) ([]topology.Change, error) {
	if r.down() {
		return n.dropSessions(r, st)
	}
	s := r.record()
	ch, err := n.put(st, r.deleted(), s)
	if err != nil {
		return nil, err
	}
	id := r.LocalIP + "|" + r.RemoteIP
	if r.deleted() {
		delete(n.sessions, id)
	} else {
		n.sessions[id] = sessionRef{routerIP: r.RouterIP, remoteIP: r.RemoteIP, session: s}
	}
	return ch, nil
}

// dropSessions removes the BGP session record of a peer that went down. A
// peer-down says the BGP session ended, nothing about the IGP topology the
// session carried, so only the session record goes; BGP-LS elements are removed
// only by their own del messages. The down message has no local side, so
// sessions match on the router and the remote peer address.
func (n *Normalizer) dropSessions(r *peer, st normalize.Stamp) ([]topology.Change, error) {
	var muts []normalize.Mutation
	for id, s := range n.sessions {
		if s.remoteIP != r.RemoteIP || (r.RouterIP != "" && s.routerIP != r.RouterIP) {
			continue
		}
		muts = append(muts, normalize.Mutation{Record: s.session, Delete: true})
		delete(n.sessions, id)
	}
	return n.norm.Apply(n.src, st, muts...)
}

// decode unmarshals a message into T and hands it to f with the time the
// message carries. T must embed header.
func decode[T any](m topology.Message, f func(*T, normalize.Stamp) ([]topology.Change, error)) ([]topology.Change, error) {
	var rec T
	if err := json.Unmarshal(m.Payload, &rec); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	var h header
	if err := json.Unmarshal(m.Payload, &h); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	var ts time.Time
	if h.Timestamp != "" {
		ts, _ = time.Parse(time.RFC3339Nano, h.Timestamp) // an unparsable time is left zero
	}
	return f(&rec, normalize.Stamp{At: ts, Topic: m.Topic})
}
