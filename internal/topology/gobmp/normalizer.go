// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package gobmp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology"
	"github.com/segmentrouting/ddte/internal/topology/sources"
)

// Source is the name this adapter puts on every change.
const Source = "gobmp"

// Normalizer implements topology.Adapter for GoBMP messages.
//
// It keeps the raw records it has seen and, after each message, rebuilds only
// the normalized elements that message can have changed, then reports the ones
// whose content differs from what it reported before. Because every element is
// rebuilt from raw records, the result does not depend on the order messages
// arrive in, and a replayed message changes nothing.
type Normalizer struct {
	log *slog.Logger

	// Raw state.
	nodes         map[string]*nodeState
	links         map[string]map[int]*lsLink // link key -> protocol ID -> record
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
	lastTS  time.Time // timestamp of the last message applied

	batchBase map[string]*built // state at Begin, nil outside a batch

	// Source tracking. A record is held by the BMP router and peer it came
	// from, and an element lasts while any source holds it. payloads keeps
	// the last message of each tracked record, so a record can be withdrawn
	// when its last source lets go without a withdrawal message.
	tracker    *sources.Tracker[string]
	payloads   map[string]trackedRecord
	peerByConn map[sources.ID]map[string]bool // source -> session IDs it announced
	now        func() time.Time
}

type trackedRecord struct {
	topic string
	data  []byte
}

// Option changes how a Normalizer behaves.
type Option func(*Normalizer)

// WithSourceTimers sets the hold-down and the sweep window; see package
// sources. A zero value takes the default.
func WithSourceTimers(holdDown, sweepWindow time.Duration) Option {
	return func(n *Normalizer) {
		n.tracker = sources.New[string](sources.Options{HoldDown: holdDown, SweepWindow: sweepWindow})
	}
}

// WithClock sets where the Normalizer reads the time for source events, which
// a test replaces.
func WithClock(now func() time.Time) Option { return func(n *Normalizer) { n.now = now } }

type built struct {
	key  string
	elem *topologypb.Element
}

type bgpID struct {
	ASN uint32
	ID  string
}

type nodeState struct {
	recs map[int]*lsNode
	sids map[string]*lsSID // protocol + "|" + SID + "|" + MT
}

type advertState struct {
	rec       *lsPrefix
	prefixKey string
	nodeKey   string
	discr     string
	advertKey string
}

type peeringState struct {
	session *peer
	epe     *lsLink
}

// New returns an empty Normalizer. A nil logger discards logs.
func New(log *slog.Logger, opts ...Option) *Normalizer {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	n := &Normalizer{
		log:           log,
		nodes:         map[string]*nodeState{},
		links:         map[string]map[int]*lsLink{},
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
		tracker:       sources.New[string](sources.Options{}),
		payloads:      map[string]trackedRecord{},
		peerByConn:    map[sources.ID]map[string]bool{},
		now:           time.Now,
	}
	for _, o := range opts {
		o(n)
	}
	return n
}

var _ topology.Adapter = (*Normalizer)(nil)

// Apply processes one GoBMP message. Topics the adapter does not handle yet
// (unicast and VPN prefixes) are ignored without error.
func (n *Normalizer) Apply(m topology.Message) ([]topology.Change, error) {
	var (
		h   header
		err error
	)
	switch m.Topic {
	case "ls_node":
		h, err = applyTracked(n, m, nodeID, n.applyNode)
	case "ls_srv6_sid":
		h, err = applyTracked(n, m, sidID, n.applySID)
	case "ls_link":
		h, err = applyTracked(n, m, linkID, n.applyLink)
	case "ls_prefix":
		h, err = applyTracked(n, m, prefixID, n.applyPrefix)
	case "peer":
		h, err = apply(m.Payload, n.applyPeer)
	default:
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", m.Topic, err)
	}
	var ts time.Time
	if h.Timestamp != "" {
		ts, _ = time.Parse(time.RFC3339Nano, h.Timestamp) // an unparsable time is left zero
	}
	n.lastTS = ts
	return n.flush(ts), nil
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
		return topology.Change{Op: op, Element: e, ObservedAt: n.lastTS, Source: Source}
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

// apply decodes a payload into T and hands it to f. T must embed header.
func apply[T any](payload []byte, f func(*T) error) (header, error) {
	var rec T
	if err := json.Unmarshal(payload, &rec); err != nil {
		return header{}, fmt.Errorf("decode: %w", err)
	}
	var h header
	if err := json.Unmarshal(payload, &h); err != nil {
		return header{}, fmt.Errorf("decode: %w", err)
	}
	return h, f(&rec)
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

func (n *Normalizer) applyNode(r *lsNode) error {
	if r.IGPRouterID == "" {
		return errors.New("igp_router_id is required")
	}
	if r.ProtocolID == protoBGP {
		return nil // BGP-LS records of protocol BGP are not IGP routers
	}
	key := topology.NodeKey(r.DomainID, r.IGPRouterID)
	ns := n.nodeState(key)
	if r.deleted() {
		delete(ns.recs, r.ProtocolID)
	} else {
		ns.recs[r.ProtocolID] = r
	}
	n.dropIfEmpty(key)
	n.markDirty("node/" + key)
	return nil
}

func (n *Normalizer) applySID(r *lsSID) error {
	if r.IGPRouterID == "" || r.SID == "" {
		return errors.New("igp_router_id and srv6_sid are required")
	}
	key := topology.NodeKey(r.DomainID, r.IGPRouterID)
	ns := n.nodeState(key)
	// A router in both IS-IS levels advertises a SID at each level, and each
	// level withdraws its own, so the protocol is part of the identity.
	id := fmt.Sprintf("%d|%s|%v", r.ProtocolID, r.SID, []uint32(r.MTID))
	if r.deleted() {
		delete(ns.sids, id)
	} else {
		ns.sids[id] = r
	}
	n.dropIfEmpty(key)
	n.markDirty("node/" + key)
	return nil
}

func (n *Normalizer) nodeState(key string) *nodeState {
	ns, ok := n.nodes[key]
	if !ok {
		ns = &nodeState{recs: map[int]*lsNode{}, sids: map[string]*lsSID{}}
		n.nodes[key] = ns
	}
	return ns
}

func (n *Normalizer) dropIfEmpty(key string) {
	if ns := n.nodes[key]; ns != nil && len(ns.recs) == 0 && len(ns.sids) == 0 {
		delete(n.nodes, key)
	}
}

func (n *Normalizer) applyLink(r *lsLink) error {
	if r.ProtocolID == protoBGP {
		return n.applyEPE(r)
	}
	if protocolOf(r.ProtocolID) == topologypb.Protocol_PROTOCOL_UNSPECIFIED {
		return nil // direct and static links are not IGP adjacencies
	}
	if r.IGPRouterID == "" || r.RemoteIGPRouterID == "" {
		return errors.New("igp_router_id and remote_igp_router_id are required")
	}
	if r.LocalLinkID == nil && r.LocalIP == "" {
		return errors.New("a link needs a local link ID or local IP")
	}
	if r.RemoteLinkID == nil && r.RemoteIP == "" {
		return errors.New("a link needs a remote link ID or remote IP")
	}
	key := linkKey(r)
	recs := n.links[key]
	if recs == nil {
		recs = map[int]*lsLink{}
		n.links[key] = recs
	}
	if r.deleted() {
		delete(recs, r.ProtocolID)
		if len(recs) == 0 {
			delete(n.links, key)
		}
	} else {
		recs[r.ProtocolID] = r
	}
	n.markDirty("link/" + key)
	return nil
}

func linkKey(r *lsLink) string {
	return topology.LinkKey(r.DomainID, mtOf(r.MTID),
		topology.NodeKey(r.DomainID, r.IGPRouterID), topology.LinkEnd(r.LocalLinkID, r.LocalIP),
		topology.NodeKey(r.DomainID, r.RemoteIGPRouterID), topology.LinkEnd(r.RemoteLinkID, r.RemoteIP))
}

func mtOf(m mtList) uint32 {
	if len(m) == 0 {
		return 0
	}
	return m[0]
}

func (n *Normalizer) applyEPE(r *lsLink) error {
	if r.LocalIP == "" || r.RemoteIP == "" || r.BGPRouterID == "" || r.BGPRemoteRouterID == "" {
		return errors.New("an EPE link needs local and remote IPs and BGP router IDs")
	}
	n.updateSession(r.LocalIP+"|"+r.RemoteIP, func(ps *peeringState) {
		if r.deleted() {
			ps.epe = nil
		} else {
			ps.epe = r
		}
	})
	return nil
}

func (n *Normalizer) applyPeer(r *peer) error {
	src := sourceOf(r.RouterIP, r.RemoteIP)
	if r.down() || r.deleted() {
		// The session is gone, and so is what the router learned over it, once
		// the hold-down ends (package sources).
		n.tracker.Down(src, n.now())
		n.dropSessionsOf(src)
		if r.down() || r.LocalIP == "" || r.LocalBGPID == "" || r.RemoteBGPID == "" {
			return nil // a down message names only the peer
		}
	} else {
		n.tracker.Up(src, n.now())
	}
	if r.LocalIP == "" || r.RemoteIP == "" || r.LocalBGPID == "" || r.RemoteBGPID == "" {
		return errors.New("a peer message needs local and remote IPs and BGP IDs")
	}
	id := r.LocalIP + "|" + r.RemoteIP
	n.updateSession(id, func(ps *peeringState) {
		if r.deleted() {
			ps.session = nil
		} else {
			ps.session = r
		}
	})
	if src != "" && !r.deleted() {
		if n.peerByConn[src] == nil {
			n.peerByConn[src] = map[string]bool{}
		}
		n.peerByConn[src][id] = true
	}
	return nil
}

// dropSessionsOf removes the BGP sessions a source announced.
func (n *Normalizer) dropSessionsOf(src sources.ID) {
	for id := range n.peerByConn[src] {
		n.updateSession(id, func(ps *peeringState) { ps.session = nil })
	}
	delete(n.peerByConn, src)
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
		ids = append(ids, bgpID{ps.epe.LocalNodeASN, ps.epe.BGPRouterID}, bgpID{ps.epe.RemoteNodeASN, ps.epe.BGPRemoteRouterID})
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

func (n *Normalizer) applyPrefix(r *lsPrefix) error {
	if protocolOf(r.ProtocolID) == topologypb.Protocol_PROTOCOL_UNSPECIFIED {
		return nil
	}
	if r.IGPRouterID == "" || r.Prefix == "" {
		return errors.New("igp_router_id and prefix are required")
	}
	pk := topology.PrefixKey(r.Prefix, r.PrefixLen, "")
	nk := topology.NodeKey(r.DomainID, r.IGPRouterID)
	discr := protocolLabel(r.ProtocolID)
	id := topology.AdvertisementKey(pk, nk, discr)
	if r.deleted() {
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
	return nil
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
		out = append(out, topology.Change{Op: op, Element: e, ObservedAt: ts, Source: Source})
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

// sourceOf names the source of a record: the BMP router and the BGP peer it
// was learned from. A record that does not say is untracked, and behaves as
// one source that never goes away.
func sourceOf(routerIP, peerIP string) sources.ID {
	if routerIP == "" || peerIP == "" {
		return ""
	}
	return sources.ID(routerIP + "|" + peerIP)
}

// applyTracked decodes a message and applies it, keeping track of which source
// holds the record. identify returns the record's identity and header; an empty
// identity means the record is not tracked (the apply function rejects or
// ignores it). A withdrawal from one source leaves the record in place while
// another source still holds it.
func applyTracked[T any](n *Normalizer, m topology.Message, identify func(*T) (string, *header), f func(*T) error) (header, error) {
	var rec T
	if err := json.Unmarshal(m.Payload, &rec); err != nil {
		return header{}, fmt.Errorf("decode: %w", err)
	}
	id, h := identify(&rec)
	src := sourceOf(h.RouterIP, h.PeerIP)
	if id == "" || src == "" {
		return *h, f(&rec)
	}
	if h.deleted() {
		if !n.tracker.Release(src, id) {
			return *h, nil // another source still holds it
		}
		delete(n.payloads, id)
		return *h, f(&rec)
	}
	if err := f(&rec); err != nil {
		return *h, err
	}
	n.tracker.Hold(src, id)
	n.payloads[id] = trackedRecord{topic: m.Topic, data: m.Payload}
	return *h, nil
}

func nodeID(r *lsNode) (string, *header) {
	if r.IGPRouterID == "" || r.ProtocolID == protoBGP {
		return "", &r.header
	}
	return fmt.Sprintf("node|%s|%d", topology.NodeKey(r.DomainID, r.IGPRouterID), r.ProtocolID), &r.header
}

func sidID(r *lsSID) (string, *header) {
	if r.IGPRouterID == "" || r.SID == "" {
		return "", &r.header
	}
	return fmt.Sprintf("sid|%s|%d|%s|%v", topology.NodeKey(r.DomainID, r.IGPRouterID), r.ProtocolID, r.SID, []uint32(r.MTID)), &r.header
}

func linkID(r *lsLink) (string, *header) {
	switch {
	case r.ProtocolID == protoBGP:
		if r.LocalIP == "" || r.RemoteIP == "" {
			return "", &r.header
		}
		return "epe|" + r.LocalIP + "|" + r.RemoteIP, &r.header
	case protocolOf(r.ProtocolID) == topologypb.Protocol_PROTOCOL_UNSPECIFIED,
		r.IGPRouterID == "", r.RemoteIGPRouterID == "",
		r.LocalLinkID == nil && r.LocalIP == "", r.RemoteLinkID == nil && r.RemoteIP == "":
		return "", &r.header
	}
	return fmt.Sprintf("link|%s|%d", linkKey(r), r.ProtocolID), &r.header
}

func prefixID(r *lsPrefix) (string, *header) {
	if protocolOf(r.ProtocolID) == topologypb.Protocol_PROTOCOL_UNSPECIFIED || r.IGPRouterID == "" || r.Prefix == "" {
		return "", &r.header
	}
	pk := topology.PrefixKey(r.Prefix, r.PrefixLen, "")
	nk := topology.NodeKey(r.DomainID, r.IGPRouterID)
	return "advert|" + topology.AdvertisementKey(pk, nk, protocolLabel(r.ProtocolID)), &r.header
}

// Expire applies the source timers at now: a lost BMP peer whose hold-down has
// ended, and a peer that came back and has not sent again some of what it held
// within the sweep window, stop holding those records, and a record no source
// holds is withdrawn. It returns the resulting changes. The ingestor calls it
// regularly.
func (n *Normalizer) Expire(now time.Time) []topology.Change {
	gone := n.tracker.Expire(now)
	for _, id := range gone {
		rec, ok := n.payloads[id]
		if !ok {
			continue
		}
		delete(n.payloads, id)
		if err := n.retire(rec); err != nil {
			n.log.Warn("could not withdraw a record its sources dropped", "record", id, "error", err)
		}
	}
	if len(gone) == 0 {
		return nil
	}
	return n.flush(now)
}

// retire applies a record's last message again as a withdrawal.
func (n *Normalizer) retire(rec trackedRecord) error {
	switch rec.topic {
	case "ls_node":
		return retireAs(rec.data, n.applyNode)
	case "ls_srv6_sid":
		return retireAs(rec.data, n.applySID)
	case "ls_link":
		return retireAs(rec.data, n.applyLink)
	case "ls_prefix":
		return retireAs(rec.data, n.applyPrefix)
	}
	return fmt.Errorf("no withdrawal for topic %q", rec.topic)
}

func retireAs[T any](data []byte, f func(*T) error) error {
	var rec map[string]json.RawMessage
	if err := json.Unmarshal(data, &rec); err != nil {
		return err
	}
	rec["action"] = json.RawMessage(`"del"`)
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	var r T
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	return f(&r)
}
