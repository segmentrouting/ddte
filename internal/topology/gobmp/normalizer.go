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
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology"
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
	lastTS  time.Time // timestamp of the last message applied

	batchBase map[string]*built // state at Begin, nil outside a batch

	topic string // topic of the message being applied, for logs and counts

	mu     sync.Mutex
	counts map[string]uint64 // "topic/reason" -> messages left out
}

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
func New(log *slog.Logger) *Normalizer {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Normalizer{
		log:           log,
		nodes:         map[string]*nodeState{},
		links:         map[string]map[int]*lsLink{},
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
	}
}

var _ topology.Adapter = (*Normalizer)(nil)

// Reasons a message is left out, as they appear in logs and in Counts.
const (
	reasonUnhandledTopic = "unhandled_topic"
	reasonNotIGP         = "not_igp"
	reasonBGPNode        = "bgp_node"
	reasonRejected       = "rejected"
	reasonNoMatch        = "delete_matches_nothing"
	reasonAmbiguous      = "delete_matches_several"
)

// Counts returns how many messages were left out, keyed "topic/reason": ones
// the adapter ignores by design, ones it rejects as malformed, and deletes it
// could not match to exactly one stored record. The Normalizer is otherwise
// used from one goroutine; this is safe to call from another.
func (n *Normalizer) Counts() map[string]uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make(map[string]uint64, len(n.counts))
	for k, v := range n.counts {
		out[k] = v
	}
	return out
}

// skip counts a message left out and logs why at debug. Payloads are not
// logged: a topic and a reason are enough to see what was dropped.
func (n *Normalizer) skip(reason string, args ...any) {
	n.mu.Lock()
	n.counts[n.topic+"/"+reason]++
	n.mu.Unlock()
	n.log.Debug("topology message left out", append([]any{"topic", n.topic, "reason", reason}, args...)...)
}

// Apply processes one GoBMP message. Topics the adapter does not handle yet
// (unicast and VPN prefixes) are ignored without error, and counted.
func (n *Normalizer) Apply(m topology.Message) ([]topology.Change, error) {
	var (
		h   header
		err error
	)
	n.topic = m.Topic
	switch m.Topic {
	case "ls_node":
		h, err = apply(m.Payload, n.applyNode)
	case "ls_srv6_sid":
		h, err = apply(m.Payload, n.applySID)
	case "ls_link":
		h, err = apply(m.Payload, n.applyLink)
	case "ls_prefix":
		h, err = apply(m.Payload, n.applyPrefix)
	case "peer":
		h, err = apply(m.Payload, n.applyPeer)
	default:
		n.skip(reasonUnhandledTopic)
		return nil, nil
	}
	if err != nil {
		n.skip(reasonRejected, "error", err)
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
		n.skip(reasonBGPNode) // BGP-LS records of protocol BGP are not IGP routers
		return nil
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
		if _, ok := ns.sids[id]; ok {
			delete(ns.sids, id)
		} else if len(r.MTID) == 0 {
			n.deleteSIDAnyMT(ns, r)
		} else {
			n.skip(reasonNoMatch, "sid", r.SID)
		}
	} else {
		ns.sids[id] = r
	}
	n.dropIfEmpty(key)
	n.markDirty("node/" + key)
	return nil
}

// deleteSIDAnyMT handles a SID del that names no MT: it removes the one stored
// SID with the same protocol and address, whatever its MT. Two of them, or
// none, is counted and left alone.
func (n *Normalizer) deleteSIDAnyMT(ns *nodeState, r *lsSID) {
	var found []string
	for id, s := range ns.sids {
		if s.ProtocolID == r.ProtocolID && s.SID == r.SID {
			found = append(found, id)
		}
	}
	switch len(found) {
	case 1:
		delete(ns.sids, found[0])
	case 0:
		n.skip(reasonNoMatch, "sid", r.SID)
	default:
		n.skip(reasonAmbiguous, "sid", r.SID, "candidates", len(found))
	}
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
		n.skip(reasonNotIGP) // direct and static links are not IGP adjacencies
		return nil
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
	if r.deleted() {
		if _, ok := n.links[key][r.ProtocolID]; !ok && (r.LocalLinkID == nil || r.RemoteLinkID == nil) {
			// GoBMP's del carries the interface addresses but not the link IDs
			// its add had, so the key above names no stored link. Find the one
			// link with the same nodes and addresses instead.
			k, ok := n.linkByAddresses(r)
			if !ok {
				return nil
			}
			key = k
		}
		n.removeLink(key, r.ProtocolID)
	} else {
		recs := n.links[key]
		if recs == nil {
			recs = map[int]*lsLink{}
			n.links[key] = recs
		}
		recs[r.ProtocolID] = r
		n.indexLink(key)
	}
	n.markDirty("link/" + key)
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
func addrKey(r *lsLink) string {
	return fmt.Sprintf("%d|%d|%s|%s|%s|%s", r.DomainID, mtOf(r.MTID), r.IGPRouterID, r.RemoteIGPRouterID, r.LocalIP, r.RemoteIP)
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
func (n *Normalizer) linkByAddresses(r *lsLink) (string, bool) {
	var found []string
	for k := range n.addrLinks[addrKey(r)] {
		if _, ok := n.links[k][r.ProtocolID]; ok {
			found = append(found, k)
		}
	}
	switch len(found) {
	case 1:
		return found[0], true
	case 0:
		n.skip(reasonNoMatch, "local_ip", r.LocalIP, "remote_ip", r.RemoteIP)
	default:
		n.skip(reasonAmbiguous, "local_ip", r.LocalIP, "remote_ip", r.RemoteIP, "candidates", len(found))
	}
	return "", false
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
	if r.down() {
		n.dropSessions(r)
		return nil
	}
	if r.LocalIP == "" || r.RemoteIP == "" || r.LocalBGPID == "" || r.RemoteBGPID == "" {
		return errors.New("a peer message needs local and remote IPs and BGP IDs")
	}
	n.updateSession(r.LocalIP+"|"+r.RemoteIP, func(ps *peeringState) {
		if r.deleted() {
			ps.session = nil
		} else {
			ps.session = r
		}
	})
	return nil
}

// dropSessions removes the BGP session record of a peer that went down. A
// peer-down says the BGP session ended, nothing about the IGP topology the
// session carried, so only the session record goes; BGP-LS elements are removed
// only by their own del messages. The down message has no local side, so
// sessions match on the router and the remote peer address.
func (n *Normalizer) dropSessions(r *peer) {
	for id, ps := range n.sessions {
		s := ps.session
		if s == nil || s.RemoteIP != r.RemoteIP || (r.RouterIP != "" && s.RouterIP != r.RouterIP) {
			continue
		}
		n.updateSession(id, func(ps *peeringState) { ps.session = nil })
	}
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
		n.skip(reasonNotIGP)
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
