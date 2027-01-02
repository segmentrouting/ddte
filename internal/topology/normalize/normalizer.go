// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package normalize

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology"
	"github.com/segmentrouting/ddte/internal/topology/sources"
)

// Normalizer builds normalized elements from raw records.
//
// It keeps the raw records it has seen and, after each mutation, rebuilds only
// the normalized elements that mutation can have changed, then reports the
// ones whose content differs from what it reported before. Because every
// element is rebuilt from raw records, the result does not depend on the order
// records arrive in, and a record sent again changes nothing.
//
// A Normalizer is used from one goroutine, except Counts, which is safe to
// call from another.
type Normalizer struct {
	log    *slog.Logger
	source string // names the adapter on every change

	// tracker holds every source's records; the maps below hold the records
	// that win, merged per element, and are what the builders read.
	tracker *sources.Tracker[rawKey, Record]
	self    sources.Source // the source New made, for Source

	// Raw state.
	nodes         map[string]*nodeState
	links         map[string]map[int]*Link   // link key -> protocol ID -> record
	linkAddrs     map[string]map[string]bool // link key -> address keys it is indexed under
	addrLinks     map[string]map[string]bool // address key -> link keys, for deletes without link IDs
	adverts       map[string]*advertState
	prefixAdverts map[string]map[string]bool // prefix key -> advert IDs
	sessions      map[string]*peeringState   // "localIP|remoteIP"
	bgpRefs       map[string]map[string]bool // BGP node key -> peering state IDs
	bgpParts      map[string]bgpID

	// Indexes over built nodes, used to resolve references from other records.
	ridIndex map[string]map[string]bool // router ID -> node keys
	nodeRIDs map[string][]string        // node key -> router IDs it was indexed under
	asnCount map[uint32]int             // IGP ASNs, counted over nodes
	nodeASN  map[string]uint32

	// Derived state and dependency tracking.
	emitted map[string]*built          // builder ID -> what was last reported
	deps    map[string][]string        // builder ID -> tokens it reads
	rev     map[string]map[string]bool // token -> builder IDs reading it
	dirty   map[string]bool
	lastTS  time.Time // timestamp of the last mutation applied

	batchBase map[string]*built // state at Begin, nil outside a batch

	topic string // label of the mutation being applied, for logs and counts

	mu     sync.Mutex
	counts map[string]uint64 // "topic/reason" -> messages left out
}

// rawKey names a record in the tracker: its kind and the identity at which a
// source's record replaces its earlier one. The merging of records for one
// element stays in the Normalizer.
type rawKey struct {
	kind byte
	id   string
}

const (
	kindNode byte = iota + 1
	kindSID
	kindLink
	kindPrefix
	kindEPE
	kindSession
)

type built struct {
	key  string
	elem *topologypb.Element
}

type bgpID struct {
	ASN uint32
	ID  string
}

type nodeState struct {
	recs map[int]*Node
	sids map[string]*SID // protocol + "|" + SID + "|" + MT
}

type advertState struct {
	rec       *Prefix
	prefixKey string
	nodeKey   string
	discr     string
	advertKey string
}

type peeringState struct {
	session *Session
	epe     *EPELink
}

// Config configures a Normalizer with several sources of records.
type Config struct {
	Log *slog.Logger
	// Source names the adapter on every change, for example "gobmp".
	Source string
	// Kinds and Sources are the tracker's: kinds in priority order, and the
	// sources of records, each of one kind.
	Kinds   []sources.Kind
	Sources []sources.SourceConfig
	// Now is the clock the tracker uses for recency and hold-downs. The
	// default is time.Now.
	Now func() time.Time
	// KeepLast is the tracker's: elements of a lost source stay past its
	// hold-down while no other source is live.
	KeepLast bool
}

// New returns an empty Normalizer whose changes name source as theirs. It has
// one source of records, which is never lost and never sends a Start or End:
// the records it is given hold until they are withdrawn, which is how the
// platform's GoBMP feed works. A nil logger discards logs.
func New(log *slog.Logger, source string) *Normalizer {
	n, err := NewWithSources(Config{
		Log: log, Source: source,
		Kinds:   []sources.Kind{{Name: "default"}},
		Sources: []sources.SourceConfig{{Name: source, Kind: "default"}},
	})
	if err != nil {
		panic("normalize: the built-in tracker configuration is invalid: " + err.Error())
	}
	n.self, _ = n.tracker.Source(source)
	return n
}

// NewWithSources returns an empty Normalizer with the sources in cfg. A source
// that sends Start and End has what it did not send again removed at End, and
// a source that is lost keeps its records for its kind's hold-down (see
// internal/topology/sources).
func NewWithSources(cfg Config) (*Normalizer, error) {
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	tr, err := sources.New[rawKey, Record](sources.Config[Record]{
		Kinds: cfg.Kinds, Sources: cfg.Sources, Equal: equalRecords, Now: now, KeepLast: cfg.KeepLast,
	})
	if err != nil {
		return nil, err
	}
	return &Normalizer{
		log:           log,
		source:        cfg.Source,
		tracker:       tr,
		nodes:         map[string]*nodeState{},
		links:         map[string]map[int]*Link{},
		linkAddrs:     map[string]map[string]bool{},
		addrLinks:     map[string]map[string]bool{},
		counts:        map[string]uint64{},
		adverts:       map[string]*advertState{},
		prefixAdverts: map[string]map[string]bool{},
		sessions:      map[string]*peeringState{},
		bgpRefs:       map[string]map[string]bool{},
		bgpParts:      map[string]bgpID{},
		ridIndex:      map[string]map[string]bool{},
		nodeRIDs:      map[string][]string{},
		asnCount:      map[uint32]int{},
		nodeASN:       map[string]uint32{},
		emitted:       map[string]*built{},
		deps:          map[string][]string{},
		rev:           map[string]map[string]bool{},
		dirty:         map[string]bool{},
	}, nil
}

// Source is the tracker's handle for the one source New made. A Normalizer
// made with NewWithSources has none; use SourceByName.
func (n *Normalizer) Source() sources.Source { return n.self }

// SourceByName returns the handle of a configured source.
func (n *Normalizer) SourceByName(name string) (sources.Source, bool) { return n.tracker.Source(name) }

// SourceStart begins a source's dump: what it holds is marked, and what it does not
// send again before End is removed then.
func (n *Normalizer) SourceStart(src sources.Source) { n.tracker.Start(src) }

// SourceEnd finishes a source's dump, removes what it did not send again, and
// returns the changes to the normalized elements.
func (n *Normalizer) SourceEnd(src sources.Source, st Stamp) ([]topology.Change, error) {
	n.topic = st.Topic
	n.absorb(n.tracker.End(src))
	n.lastTS = st.At
	return n.flush(st.At), nil
}

// SourceLost says a source's session dropped. Its records are held until the
// hold-down of its kind passes; see Advance.
func (n *Normalizer) SourceLost(src sources.Source) { n.tracker.Lost(src) }

// Advance expires the hold-downs that have passed and returns the changes to
// the normalized elements. The owner calls it from its own loop.
func (n *Normalizer) Advance(st Stamp) []topology.Change {
	n.topic = st.Topic
	n.absorb(n.tracker.Advance())
	n.lastTS = st.At
	return n.flush(st.At)
}

// SourceState is where a source stands: up, lost or expired.
func (n *Normalizer) SourceState(src sources.Source) sources.State { return n.tracker.State(src) }

// LastEnd is when a source last finished a dump, and false if it never has.
func (n *Normalizer) LastEnd(src sources.Source) (time.Time, bool) { return n.tracker.LastEnd(src) }

// Frozen reports whether the topology is being held past a hold-down because no
// source is live (Config.KeepLast), and since when.
func (n *Normalizer) Frozen() (time.Time, bool) { return n.tracker.Frozen() }

// TrackerCounters returns the source tracker's counters.
func (n *Normalizer) TrackerCounters() sources.Counters { return n.tracker.Counters() }

func equalRecords(a, b Record) bool { return reflect.DeepEqual(a, b) }

// Reasons a message is left out, as they appear in logs and in Counts.
const (
	ReasonUnhandledTopic = "unhandled_topic"
	ReasonNotIGP         = "not_igp"
	ReasonBGPNode        = "bgp_node"
	ReasonRejected       = "rejected"
	ReasonNoMatch        = "delete_matches_nothing"
	ReasonAmbiguous      = "delete_matches_several"
)

// Counts returns how many messages were left out, keyed "topic/reason": ones
// ignored by design, ones rejected as malformed, and deletes that could not be
// matched to exactly one stored record. It is safe to call from another
// goroutine.
func (n *Normalizer) Counts() map[string]uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make(map[string]uint64, len(n.counts))
	for k, v := range n.counts {
		out[k] = v
	}
	return out
}

// Skip counts a message left out and logs why at debug. Payloads are not
// logged: a topic and a reason are enough to see what was dropped. Decoders
// use it for what they leave out before a record exists.
func (n *Normalizer) Skip(topic, reason string, args ...any) {
	n.mu.Lock()
	n.counts[topic+"/"+reason]++
	n.mu.Unlock()
	n.log.Debug("topology message left out", append([]any{"topic", topic, "reason", reason}, args...)...)
}

func (n *Normalizer) skip(reason string, args ...any) { n.Skip(n.topic, reason, args...) }

// Stamp says when and under which label a mutation arrived. Topic labels the
// counts and logs of what is left out (a GoBMP topic, for example).
type Stamp struct {
	At    time.Time
	Topic string
}

// Put records that source src holds r, and returns the changes to the
// normalized elements.
func (n *Normalizer) Put(src sources.Source, st Stamp, r Record) ([]topology.Change, error) {
	return n.Apply(src, st, Mutation{Record: r})
}

// Delete records that source src withdrew what r describes.
func (n *Normalizer) Delete(src sources.Source, st Stamp, r Record) ([]topology.Change, error) {
	return n.Apply(src, st, Mutation{Record: r, Delete: true})
}

// Apply applies mutations in order and returns the changes to the normalized
// elements, as one flush. A mutation that is not valid is an error and stops
// the rest.
func (n *Normalizer) Apply(src sources.Source, st Stamp, muts ...Mutation) ([]topology.Change, error) {
	n.topic = st.Topic
	for _, m := range muts {
		var err error
		switch r := m.Record.(type) {
		case *Node:
			err = n.mutNode(src, r, m.Delete)
		case *SID:
			err = n.mutSID(src, r, m.Delete)
		case *Link:
			err = n.mutLink(src, r, m.Delete)
		case *Prefix:
			err = n.mutPrefix(src, r, m.Delete)
		case *EPELink:
			err = n.mutEPE(src, r, m.Delete)
		case *Session:
			err = n.mutSession(src, r, m.Delete)
		default:
			err = fmt.Errorf("unknown record type %T", m.Record)
		}
		if err != nil {
			return nil, err
		}
	}
	n.lastTS = st.At
	return n.flush(st.At), nil
}

// Begin starts a batch: the state to report net changes against is the state
// now. Apply may be called any number of times before End; the changes it
// returns in between are not part of the net result.
func (n *Normalizer) Begin() {
	n.batchBase = make(map[string]*built, len(n.emitted))
	for id, b := range n.emitted {
		n.batchBase[id] = b // built values are replaced, never modified
	}
}

// End returns the net change since Begin and ends the batch.
func (n *Normalizer) End() []topology.Change {
	base := n.batchBase
	n.batchBase = nil
	return n.netChange(base)
}

// netChange diffs the current derived state against an earlier one. Removals
// come first, dependents before what they depend on, then creations and
// updates in dependency order, so a consumer applying the list in order never
// holds a link without its nodes.
func (n *Normalizer) netChange(before map[string]*built) []topology.Change {
	ids := map[string]bool{}
	for id := range before {
		ids[id] = true
	}
	for id := range n.emitted {
		ids[id] = true
	}
	sorted := make([]string, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if a, b := idOrder(sorted[i]), idOrder(sorted[j]); a != b {
			return a < b
		}
		return sorted[i] < sorted[j]
	})
	var removals, writes []topology.Change
	mk := func(op topologypb.ChangeOp, e *topologypb.Element) topology.Change {
		return topology.Change{Op: op, Element: e, ObservedAt: n.lastTS, Source: n.source}
	}
	for _, id := range sorted {
		old, cur := before[id], n.emitted[id]
		switch {
		case old == nil && cur == nil:
		case cur == nil:
			removals = append(removals, mk(topologypb.ChangeOp_CHANGE_OP_DELETE, old.elem))
		case old == nil:
			writes = append(writes, mk(topologypb.ChangeOp_CHANGE_OP_UPSERT, cur.elem))
		case old.key != cur.key:
			removals = append(removals, mk(topologypb.ChangeOp_CHANGE_OP_DELETE, old.elem))
			writes = append(writes, mk(topologypb.ChangeOp_CHANGE_OP_UPSERT, cur.elem))
		case !proto.Equal(old.elem, cur.elem):
			writes = append(writes, mk(topologypb.ChangeOp_CHANGE_OP_UPSERT, cur.elem))
		}
	}
	for i, j := 0, len(removals)-1; i < j; i, j = i+1, j-1 {
		removals[i], removals[j] = removals[j], removals[i]
	}
	return append(removals, writes...)
}

// Elements returns the current normalized state, ordered by kind then key.
func (n *Normalizer) Elements() []*topologypb.Element {
	type kv struct {
		order int
		key   string
		elem  *topologypb.Element
	}
	all := make([]kv, 0, len(n.emitted))
	for _, b := range n.emitted {
		all = append(all, kv{kindOrder(b.elem), b.key, b.elem})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].order != all[j].order {
			return all[i].order < all[j].order
		}
		return all[i].key < all[j].key
	})
	out := make([]*topologypb.Element, len(all))
	for i, e := range all {
		out[i] = e.elem
	}
	return out
}

// --- Raw record intake --------------------------------------------------------

func (n *Normalizer) markDirty(id string) { n.dirty[id] = true }

// maskMTs returns the MT IDs with the flag bits removed. The records a decoder
// hands over are not changed.
func maskMTs(m []uint32) []uint32 {
	if len(m) == 0 {
		return nil
	}
	out := make([]uint32, len(m))
	for i, x := range m {
		out[i] = x & MTMask
	}
	return out
}

// absorb brings the merged raw state in step with what the tracker says won.
func (n *Normalizer) absorb(changes []sources.Change[rawKey, Record]) {
	for _, c := range changes {
		removed := c.Kind == sources.Removed
		switch r := c.Value.(type) {
		case *Node:
			key := topology.NodeKey(r.DomainID, r.IGPRouterID)
			ns := n.nodeState(key)
			if removed {
				delete(ns.recs, r.Protocol)
			} else {
				ns.recs[r.Protocol] = r
			}
			n.dropIfEmpty(key)
			n.markDirty("node/" + key)
		case *SID:
			key := topology.NodeKey(r.DomainID, r.IGPRouterID)
			ns := n.nodeState(key)
			if removed {
				delete(ns.sids, sidID(r))
			} else {
				ns.sids[sidID(r)] = r
			}
			n.dropIfEmpty(key)
			n.markDirty("node/" + key)
		case *Link:
			key := linkKey(r)
			if removed {
				n.removeLink(key, r.Protocol)
			} else {
				recs := n.links[key]
				if recs == nil {
					recs = map[int]*Link{}
					n.links[key] = recs
				}
				recs[r.Protocol] = r
				n.indexLink(key)
			}
			n.markDirty("link/" + key)
		case *Prefix:
			n.absorbPrefix(r, removed)
		case *EPELink:
			n.updateSession(r.LocalIP+"|"+r.RemoteIP, func(ps *peeringState) {
				if removed {
					ps.epe = nil
				} else {
					ps.epe = r
				}
			})
		case *Session:
			n.updateSession(r.LocalIP+"|"+r.RemoteIP, func(ps *peeringState) {
				if removed {
					ps.session = nil
				} else {
					ps.session = r
				}
			})
		}
	}
}

func (n *Normalizer) mutNode(src sources.Source, in *Node, del bool) error {
	if in.IGPRouterID == "" {
		return errors.New("igp_router_id is required")
	}
	if in.Protocol == ProtoBGP {
		n.skip(ReasonBGPNode) // BGP-LS records of protocol BGP are not IGP routers
		return nil
	}
	r := *in
	r.MTIDs = maskMTs(in.MTIDs)
	k := rawKey{kindNode, fmt.Sprintf("%s|%d", topology.NodeKey(r.DomainID, r.IGPRouterID), r.Protocol)}
	if del {
		n.absorb(n.tracker.Delete(src, k))
	} else {
		n.absorb(n.tracker.Put(src, k, &r))
	}
	return nil
}

// sidID names a SID within its router. A router in both IS-IS levels
// advertises a SID at each level, and each level withdraws its own, so the
// protocol is part of the identity.
func sidID(r *SID) string { return fmt.Sprintf("%d|%s|%v", r.Protocol, r.SID, r.MTIDs) }

func sidRawKey(nodeKey, id string) rawKey { return rawKey{kindSID, nodeKey + "|" + id} }

func (n *Normalizer) mutSID(src sources.Source, in *SID, del bool) error {
	if in.IGPRouterID == "" || in.SID == "" {
		return errors.New("igp_router_id and srv6_sid are required")
	}
	r := *in
	r.MTIDs = maskMTs(in.MTIDs)
	if r.MTIDs == nil {
		r.MTIDs = []uint32{}
	}
	key := topology.NodeKey(r.DomainID, r.IGPRouterID)
	id := sidID(&r)
	if !del {
		n.absorb(n.tracker.Put(src, sidRawKey(key, id), &r))
		return nil
	}
	if ns := n.nodes[key]; ns != nil {
		if _, ok := ns.sids[id]; ok {
			n.absorb(n.tracker.Delete(src, sidRawKey(key, id)))
			return nil
		}
	}
	if len(r.MTIDs) == 0 {
		n.deleteSIDAnyMT(src, key, &r)
	} else {
		n.skip(ReasonNoMatch, "sid", r.SID)
	}
	return nil
}

// deleteSIDAnyMT handles a SID del that names no MT: it removes the one stored
// SID with the same protocol and address, whatever its MT. Two of them, or
// none, is counted and left alone.
func (n *Normalizer) deleteSIDAnyMT(src sources.Source, nodeKey string, r *SID) {
	var found []string
	if ns := n.nodes[nodeKey]; ns != nil {
		for id, s := range ns.sids {
			if s.Protocol == r.Protocol && s.SID == r.SID {
				found = append(found, id)
			}
		}
	}
	switch len(found) {
	case 1:
		n.absorb(n.tracker.Delete(src, sidRawKey(nodeKey, found[0])))
	case 0:
		n.skip(ReasonNoMatch, "sid", r.SID)
	default:
		n.skip(ReasonAmbiguous, "sid", r.SID, "candidates", len(found))
	}
}

func (n *Normalizer) nodeState(key string) *nodeState {
	ns, ok := n.nodes[key]
	if !ok {
		ns = &nodeState{recs: map[int]*Node{}, sids: map[string]*SID{}}
		n.nodes[key] = ns
	}
	return ns
}

func (n *Normalizer) dropIfEmpty(key string) {
	if ns := n.nodes[key]; ns != nil && len(ns.recs) == 0 && len(ns.sids) == 0 {
		delete(n.nodes, key)
	}
}

func linkRawKey(key string, protocol int) rawKey {
	return rawKey{kindLink, key + "|" + strconv.Itoa(protocol)}
}

func (n *Normalizer) mutLink(src sources.Source, in *Link, del bool) error {
	if protocolOf(in.Protocol) == topologypb.Protocol_PROTOCOL_UNSPECIFIED {
		n.skip(ReasonNotIGP) // direct and static links are not IGP adjacencies
		return nil
	}
	if in.IGPRouterID == "" || in.RemoteIGPRouterID == "" {
		return errors.New("igp_router_id and remote_igp_router_id are required")
	}
	if in.LocalLinkID == nil && in.LocalIP == "" {
		return errors.New("a link needs a local link ID or local IP")
	}
	if in.RemoteLinkID == nil && in.RemoteIP == "" {
		return errors.New("a link needs a remote link ID or remote IP")
	}
	r := *in
	r.MTIDs = maskMTs(in.MTIDs)
	key := linkKey(&r)
	if !del {
		n.absorb(n.tracker.Put(src, linkRawKey(key, r.Protocol), &r))
		return nil
	}
	if _, ok := n.links[key][r.Protocol]; !ok && (r.LocalLinkID == nil || r.RemoteLinkID == nil) {
		// A withdrawal may carry the interface addresses but not the link IDs
		// the add had (GoBMP's does not), so the key above names no stored
		// link. Find the one link with the same nodes and addresses instead.
		k, ok := n.linkByAddresses(&r)
		if !ok {
			return nil
		}
		key = k
	}
	n.absorb(n.tracker.Delete(src, linkRawKey(key, r.Protocol)))
	return nil
}

func (n *Normalizer) removeLink(key string, protocolID int) {
	recs := n.links[key]
	delete(recs, protocolID)
	if len(recs) == 0 {
		delete(n.links, key)
	}
	n.indexLink(key)
}

// addrKey names a link by its nodes and interface addresses, which an add and
// its del both carry.
func addrKey(r *Link) string {
	return fmt.Sprintf("%d|%d|%s|%s|%s|%s", r.DomainID, mtOf(r.MTIDs), r.IGPRouterID, r.RemoteIGPRouterID, r.LocalIP, r.RemoteIP)
}

// indexLink brings the address index in step with the records stored under a
// link key. Level 1 and Level 2 records of one link may differ in addresses
// only if the router changed them, so the index is rebuilt from what is held.
func (n *Normalizer) indexLink(key string) {
	for a := range n.linkAddrs[key] {
		delete(n.addrLinks[a], key)
		if len(n.addrLinks[a]) == 0 {
			delete(n.addrLinks, a)
		}
	}
	delete(n.linkAddrs, key)
	for _, r := range n.links[key] {
		if r.LocalIP == "" || r.RemoteIP == "" {
			continue
		}
		a := addrKey(r)
		if n.linkAddrs[key] == nil {
			n.linkAddrs[key] = map[string]bool{}
		}
		n.linkAddrs[key][a] = true
		if n.addrLinks[a] == nil {
			n.addrLinks[a] = map[string]bool{}
		}
		n.addrLinks[a][key] = true
	}
}

// linkByAddresses finds the one stored link a delete without link IDs names.
// No match, or more than one, is counted and left alone: removing a guessed
// link would take a live adjacency out of the topology.
func (n *Normalizer) linkByAddresses(r *Link) (string, bool) {
	var found []string
	for k := range n.addrLinks[addrKey(r)] {
		if _, ok := n.links[k][r.Protocol]; ok {
			found = append(found, k)
		}
	}
	switch len(found) {
	case 1:
		return found[0], true
	case 0:
		n.skip(ReasonNoMatch, "local_ip", r.LocalIP, "remote_ip", r.RemoteIP)
	default:
		n.skip(ReasonAmbiguous, "local_ip", r.LocalIP, "remote_ip", r.RemoteIP, "candidates", len(found))
	}
	return "", false
}

func linkKey(r *Link) string {
	return topology.LinkKey(r.DomainID, mtOf(r.MTIDs),
		topology.NodeKey(r.DomainID, r.IGPRouterID), topology.LinkEnd(r.LocalLinkID, r.LocalIP),
		topology.NodeKey(r.DomainID, r.RemoteIGPRouterID), topology.LinkEnd(r.RemoteLinkID, r.RemoteIP))
}

func mtOf(m []uint32) uint32 {
	if len(m) == 0 {
		return 0
	}
	return m[0]
}

func (n *Normalizer) mutEPE(src sources.Source, r *EPELink, del bool) error {
	if r.LocalIP == "" || r.RemoteIP == "" || r.BGPRouterID == "" || r.BGPRemoteRouterID == "" {
		return errors.New("an EPE link needs local and remote IPs and BGP router IDs")
	}
	k := rawKey{kindEPE, r.LocalIP + "|" + r.RemoteIP}
	if del {
		n.absorb(n.tracker.Delete(src, k))
	} else {
		cp := *r
		n.absorb(n.tracker.Put(src, k, &cp))
	}
	return nil
}

func (n *Normalizer) mutSession(src sources.Source, r *Session, del bool) error {
	if r.LocalIP == "" || r.RemoteIP == "" || r.LocalBGPID == "" || r.RemoteBGPID == "" {
		return errors.New("a peer message needs local and remote IPs and BGP IDs")
	}
	k := rawKey{kindSession, r.LocalIP + "|" + r.RemoteIP}
	if del {
		n.absorb(n.tracker.Delete(src, k))
	} else {
		cp := *r
		n.absorb(n.tracker.Put(src, k, &cp))
	}
	return nil
}

// updateSession applies f to a peering state and keeps the BGP node reference
// index and the dirty set in step.
func (n *Normalizer) updateSession(id string, f func(*peeringState)) {
	ps := n.sessions[id]
	if ps == nil {
		ps = &peeringState{}
		n.sessions[id] = ps
	}
	old := ps.bgpKeys(n)
	f(ps)
	cur := ps.bgpKeys(n)
	for _, k := range old {
		delete(n.bgpRefs[k], id)
		n.markDirty("bgpnode/" + k)
	}
	for _, k := range cur {
		if n.bgpRefs[k] == nil {
			n.bgpRefs[k] = map[string]bool{}
		}
		n.bgpRefs[k][id] = true
		n.markDirty("bgpnode/" + k)
	}
	if ps.session == nil && ps.epe == nil {
		delete(n.sessions, id)
	}
	n.markDirty("peering/" + id)
}

// bgpKeys lists the BGP speakers a peering state refers to and records their
// parts. An iBGP session refers to none.
func (ps *peeringState) bgpKeys(n *Normalizer) []string {
	var ids []bgpID
	if ps.epe != nil {
		ids = append(ids, bgpID{ps.epe.LocalASN, ps.epe.BGPRouterID}, bgpID{ps.epe.RemoteASN, ps.epe.BGPRemoteRouterID})
	}
	if s := ps.session; s != nil && s.LocalASN != s.RemoteASN {
		ids = append(ids, bgpID{s.LocalASN, s.LocalBGPID}, bgpID{s.RemoteASN, s.RemoteBGPID})
	}
	var keys []string
	for _, b := range ids {
		k := topology.BgpNodeKey(b.ASN, b.ID)
		n.bgpParts[k] = b
		keys = append(keys, k)
	}
	return keys
}

func (n *Normalizer) mutPrefix(src sources.Source, in *Prefix, del bool) error {
	if protocolOf(in.Protocol) == topologypb.Protocol_PROTOCOL_UNSPECIFIED {
		n.skip(ReasonNotIGP)
		return nil
	}
	if in.IGPRouterID == "" || in.Prefix == "" {
		return errors.New("igp_router_id and prefix are required")
	}
	r := *in
	id := topology.AdvertisementKey(topology.PrefixKey(r.Prefix, r.Length, ""), topology.NodeKey(r.DomainID, r.IGPRouterID), protocolLabel(r.Protocol))
	k := rawKey{kindPrefix, id}
	if del {
		n.absorb(n.tracker.Delete(src, k))
	} else {
		n.absorb(n.tracker.Put(src, k, &r))
	}
	return nil
}

func (n *Normalizer) absorbPrefix(r *Prefix, removed bool) {
	pk := topology.PrefixKey(r.Prefix, r.Length, "")
	nk := topology.NodeKey(r.DomainID, r.IGPRouterID)
	discr := protocolLabel(r.Protocol)
	id := topology.AdvertisementKey(pk, nk, discr)
	if removed {
		delete(n.adverts, id)
		delete(n.prefixAdverts[pk], id)
		if len(n.prefixAdverts[pk]) == 0 {
			delete(n.prefixAdverts, pk)
		}
	} else {
		n.adverts[id] = &advertState{rec: r, prefixKey: pk, nodeKey: nk, discr: discr, advertKey: id}
		if n.prefixAdverts[pk] == nil {
			n.prefixAdverts[pk] = map[string]bool{}
		}
		n.prefixAdverts[pk][id] = true
	}
	n.markDirty("advert/" + id)
	n.markDirty("prefix/" + pk)
}

// --- Rebuild and diff ---------------------------------------------------------

var kindPrefixes = []string{"node/", "bgpnode/", "prefix/", "link/", "peering/", "advert/"}

func kindOrder(e *topologypb.Element) int {
	switch e.GetKind().(type) {
	case *topologypb.Element_Node:
		return 0
	case *topologypb.Element_BgpNode:
		return 1
	case *topologypb.Element_Prefix:
		return 2
	case *topologypb.Element_Link:
		return 3
	case *topologypb.Element_BgpPeeringLink:
		return 4
	default:
		return 5
	}
}

func idOrder(id string) int {
	for i, p := range kindPrefixes {
		if strings.HasPrefix(id, p) {
			return i
		}
	}
	return len(kindPrefixes)
}

func (n *Normalizer) flush(ts time.Time) []topology.Change {
	var out []topology.Change
	emit := func(op topologypb.ChangeOp, e *topologypb.Element) {
		out = append(out, topology.Change{Op: op, Element: e, ObservedAt: ts, Source: n.source})
	}
	for len(n.dirty) > 0 {
		ids := make([]string, 0, len(n.dirty))
		for id := range n.dirty {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool {
			if a, b := idOrder(ids[i]), idOrder(ids[j]); a != b {
				return a < b
			}
			return ids[i] < ids[j]
		})
		n.dirty = map[string]bool{}
		for _, id := range ids {
			key, elem, deps := n.build(id)
			n.setDeps(id, deps)
			old := n.emitted[id]
			switch {
			case elem == nil && old == nil:
				continue
			case elem == nil:
				delete(n.emitted, id)
				emit(topologypb.ChangeOp_CHANGE_OP_DELETE, old.elem)
			default:
				if old != nil && old.key == key && proto.Equal(old.elem, elem) {
					continue
				}
				if old != nil && old.key != key {
					emit(topologypb.ChangeOp_CHANGE_OP_DELETE, old.elem)
				}
				n.emitted[id] = &built{key: key, elem: elem}
				emit(topologypb.ChangeOp_CHANGE_OP_UPSERT, elem)
			}
			if strings.HasPrefix(id, "node/") {
				n.nodeChanged(strings.TrimPrefix(id, "node/"), elem)
			}
		}
	}
	return out
}

func (n *Normalizer) setDeps(id string, deps []string) {
	for _, t := range n.deps[id] {
		delete(n.rev[t], id)
	}
	n.deps[id] = deps
	for _, t := range deps {
		if n.rev[t] == nil {
			n.rev[t] = map[string]bool{}
		}
		n.rev[t][id] = true
	}
	if len(deps) == 0 {
		delete(n.deps, id)
	}
}

func (n *Normalizer) touch(token string) {
	for id := range n.rev[token] {
		n.dirty[id] = true
	}
}

// nodeChanged refreshes the indexes other records resolve against and marks
// what reads them dirty.
func (n *Normalizer) nodeChanged(key string, elem *topologypb.Element) {
	n.touch("node:" + key)
	oldRIDs := n.nodeRIDs[key]
	for _, r := range oldRIDs {
		delete(n.ridIndex[r], key)
		n.touch("rid:" + r)
	}
	delete(n.nodeRIDs, key)
	if oldASN, ok := n.nodeASN[key]; ok {
		if n.asnCount[oldASN]--; n.asnCount[oldASN] == 0 {
			delete(n.asnCount, oldASN)
		}
		delete(n.nodeASN, key)
		n.touch("igpasn")
	}
	if elem == nil {
		return
	}
	nd := elem.GetNode()
	n.nodeRIDs[key] = nd.GetRouterIds()
	for _, r := range nd.GetRouterIds() {
		if n.ridIndex[r] == nil {
			n.ridIndex[r] = map[string]bool{}
		}
		n.ridIndex[r][key] = true
		n.touch("rid:" + r)
	}
	if nd.GetAsn() != 0 {
		n.asnCount[nd.GetAsn()]++
		n.nodeASN[key] = nd.GetAsn()
		n.touch("igpasn")
	}
}

// nodeByRouterID resolves a router ID to a node key. If several nodes claim
// it, the smallest key wins, so the answer does not depend on arrival order.
func (n *Normalizer) nodeByRouterID(rid string) (string, bool) {
	best := ""
	for k := range n.ridIndex[rid] {
		if best == "" || k < best {
			best = k
		}
	}
	return best, best != ""
}

func (n *Normalizer) nodeExists(key string) bool {
	_, ok := n.emitted["node/"+key]
	return ok
}

// build rebuilds one element from raw state. It returns the element's key, the
// element (nil if it should not exist) and the tokens it read.
func (n *Normalizer) build(id string) (key string, elem *topologypb.Element, deps []string) {
	switch {
	case strings.HasPrefix(id, "node/"):
		return n.buildNode(strings.TrimPrefix(id, "node/"))
	case strings.HasPrefix(id, "link/"):
		return n.buildLink(strings.TrimPrefix(id, "link/"))
	case strings.HasPrefix(id, "prefix/"):
		return n.buildPrefix(strings.TrimPrefix(id, "prefix/"))
	case strings.HasPrefix(id, "advert/"):
		return n.buildAdvert(strings.TrimPrefix(id, "advert/"))
	case strings.HasPrefix(id, "bgpnode/"):
		return n.buildBgpNode(strings.TrimPrefix(id, "bgpnode/"))
	case strings.HasPrefix(id, "peering/"):
		return n.buildPeering(strings.TrimPrefix(id, "peering/"))
	}
	return "", nil, nil
}
