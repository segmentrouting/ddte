// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package fake is ddte-registry in memory, behind client.Registry, for tests
// of code that uses the registry. It keeps the server's rules for the parts a
// TE agent depends on: a reservation is granted on every link or none, a
// refusal names the links and what they have available, a request with a
// stronger setup priority preempts weaker reservations (weakest first, newest
// first among equals) and the holder is told, a Move counts shared links once,
// and the first agent to ask designates itself for an association group. The
// contract tests in the parent package run one table of behaviors against this
// and the real registry, so the two cannot drift apart.
//
// It also fails on command: FailNext makes the next call of a method return an
// error, Disconnect ends the open streams so the client reconnects, and SetDown
// makes every call and stream fail until it is cleared. It models no time
// (end_time and the sweep, designation lease expiry) and no persistence.
package fake

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/caller"
	"github.com/segmentrouting/ddte/internal/registry/client"
)

const (
	maxPriority = 7
	// RenewInterval is what Designate tells the holder to renew at.
	RenewInterval = 10 * time.Second
)

// Registry is the in-memory registry. Handles for different agents come from
// As; the Registry itself acts as the agent "agent".
type Registry struct {
	mu      sync.Mutex
	links   map[string]*linkState // key -> state; a link exists once capacity is reported
	res     map[string]*reservation
	seq     int64
	version uint64
	groups  map[string]designation
	fail    map[string][]error
	down    bool
	avail   []*sub[registrypb.WatchAvailableResponse]
	pre     []*sub[registrypb.WatchPreemptionsResponse]
	opts    client.Options
}

type linkState struct{ capacity uint64 }

type reservation struct {
	owner         *commonpb.ReservationOwner
	links         map[string]uint64
	setup, hold   uint8
	id            int64
	revision      uint64
	lastChangedBy string
}

type designation struct{ agent, address string }

// New returns an empty registry. Its streams reconnect with the options' backoff
// and Sleep; the zero value reconnects after a microsecond.
func New(opts client.Options) *Registry {
	if opts.MinBackoff <= 0 {
		opts.MinBackoff = time.Microsecond
	}
	if opts.MaxBackoff < opts.MinBackoff {
		opts.MaxBackoff = opts.MinBackoff
	}
	return &Registry{links: map[string]*linkState{}, res: map[string]*reservation{}, groups: map[string]designation{}, fail: map[string][]error{}, opts: opts}
}

// Agent is a handle on the registry that acts as one agent.
type Agent struct {
	r    *Registry
	name string
}

var _ client.Registry = (*Agent)(nil)
var _ client.Registry = (*Registry)(nil)

// As returns a handle that acts as the named agent, whose identity decides
// who holds a designation and what last changed a reservation.
func (r *Registry) As(name string) *Agent { return &Agent{r: r, name: name} }

func (r *Registry) self() *Agent { return r.As("agent") }

// FailNext makes the next call of method (a client.Registry method name, such
// as "Reserve") return err, once. Calls queue in order.
func (r *Registry) FailNext(method string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fail[method] = append(r.fail[method], err)
}

// SetDown makes every call fail with UNAVAILABLE, and every open stream end,
// until it is called again with false.
func (r *Registry) SetDown(down bool) {
	r.mu.Lock()
	r.down = down
	subs := r.dropStreams(unavailable("the registry is down"))
	r.mu.Unlock()
	for _, s := range subs {
		s.wakeUp()
	}
}

// Disconnect ends every open stream with UNAVAILABLE, as a lost connection
// would; reservations and designations stay. Clients reconnect.
func (r *Registry) Disconnect() {
	r.mu.Lock()
	subs := r.dropStreams(unavailable("the connection was lost"))
	r.mu.Unlock()
	for _, s := range subs {
		s.wakeUp()
	}
}

// Streams is how many streams are open, so a test can wait for a reconnect.
func (r *Registry) Streams() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.avail) + len(r.pre)
}

// Reservations is how many reservations are held.
func (r *Registry) Reservations() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.res)
}

func (r *Registry) dropStreams(err error) []waker {
	var out []waker
	for _, s := range r.avail {
		s.end(err)
		out = append(out, s)
	}
	for _, s := range r.pre {
		s.end(err)
		out = append(out, s)
	}
	r.avail, r.pre = nil, nil
	return out
}

func unavailable(msg string) error { return status.Error(codes.Unavailable, msg) }

// begin applies a scripted failure and the down switch.
func (r *Registry) begin(method string) error {
	if q := r.fail[method]; len(q) > 0 {
		r.fail[method] = q[1:]
		return q[0]
	}
	if r.down {
		return unavailable("the registry is down")
	}
	return nil
}

// --- Bandwidth ----------------------------------------------------------------

type linkReq struct {
	key string
	bps uint64
	cap *uint64
}

func validateLinks(links []*registrypb.LinkBandwidth) ([]linkReq, error) {
	if len(links) == 0 {
		return nil, caller.Invalid("the request names no links")
	}
	seen := map[string]bool{}
	out := make([]linkReq, 0, len(links))
	for i, l := range links {
		switch {
		case l.GetLinkKey() == "":
			return nil, caller.Invalid(fmt.Sprintf("link %d has an empty link_key", i))
		case seen[l.GetLinkKey()]:
			return nil, caller.Invalid(fmt.Sprintf("link_key %q appears twice", l.GetLinkKey()))
		case l.GetBandwidthBps() == 0:
			return nil, caller.Invalid(fmt.Sprintf("link %d: bandwidth_bps must be positive", i))
		}
		seen[l.GetLinkKey()] = true
		lr := linkReq{key: l.GetLinkKey(), bps: l.GetBandwidthBps()}
		if l.LinkCapacityBps != nil {
			c := l.GetLinkCapacityBps()
			lr.cap = &c
		}
		out = append(out, lr)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out, nil
}

func ownerKey(o *commonpb.ReservationOwner) (string, error) {
	switch v := o.GetOwner().(type) {
	case *commonpb.ReservationOwner_SrPolicy:
		p := v.SrPolicy
		if p.GetHeadend() == "" || p.GetColor() == 0 {
			return "", caller.Invalid("sr_policy needs a headend and a non-zero color")
		}
		return "sr|" + p.GetHeadend() + "|" + strconv.FormatUint(uint64(p.GetColor()), 10) + "|" + p.GetEndpoint(), nil
	case *commonpb.ReservationOwner_PathClass:
		if v.PathClass.GetClassId() == "" {
			return "", caller.Invalid("path_class class_id is empty")
		}
		return "pc|" + v.PathClass.GetClassId(), nil
	}
	return "", caller.Invalid("the request names no owner")
}

// held is what other reservations hold on a link at a hold priority no weaker
// than setup, which is what cannot be preempted.
func (r *Registry) availableAt(link string, setup uint8, except *reservation) uint64 {
	ls := r.links[link]
	var used uint64
	for _, x := range r.res {
		if x == except {
			continue
		}
		if b, ok := x.links[link]; ok && x.hold <= setup {
			used += b
		}
	}
	if used >= ls.capacity {
		return 0
	}
	return ls.capacity - used
}

func (r *Registry) total(link string, except *reservation) uint64 {
	var n uint64
	for _, x := range r.res {
		if x != except {
			n += x.links[link]
		}
	}
	return n
}

// plan admits want (link -> amount) for requester (nil for a new reservation)
// at setup priority. It returns shortfalls, or the victims to preempt.
func (r *Registry) plan(setup uint8, want []linkReq, requester *reservation) ([]*registrypb.LinkShortfall, []*reservation) {
	var short []*registrypb.LinkShortfall
	for _, w := range want {
		if requester != nil && w.bps <= requester.links[w.key] {
			continue
		}
		ls := r.links[w.key]
		if ls == nil {
			short = append(short, &registrypb.LinkShortfall{LinkKey: w.key, RequestedBps: w.bps})
			continue
		}
		avail := r.availableAt(w.key, setup, requester)
		if r.total(w.key, requester) > ls.capacity || w.bps > avail {
			short = append(short, &registrypb.LinkShortfall{LinkKey: w.key, RequestedBps: w.bps, AvailableBps: avail})
		}
	}
	if len(short) > 0 {
		return short, nil
	}
	var victims []*reservation
	gone := map[int64]bool{}
	for _, w := range want {
		if requester != nil && w.bps <= requester.links[w.key] {
			continue
		}
		ls := r.links[w.key]
		var held uint64
		var cands []*reservation
		for _, x := range r.res {
			if x == requester || gone[x.id] || x.links[w.key] == 0 {
				continue
			}
			held += x.links[w.key]
			if x.hold > setup {
				cands = append(cands, x)
			}
		}
		if held+w.bps <= ls.capacity {
			continue
		}
		need := held + w.bps - ls.capacity
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].hold != cands[j].hold {
				return cands[i].hold > cands[j].hold
			}
			return cands[i].id > cands[j].id // newer first
		})
		var freed uint64
		for _, c := range cands {
			if freed >= need {
				break
			}
			gone[c.id] = true
			victims = append(victims, c)
			freed += c.links[w.key]
		}
	}
	return nil, victims
}

func (r *Registry) report(links []linkReq) []string {
	var touched []string
	for _, l := range links {
		if l.cap == nil {
			continue
		}
		if ls := r.links[l.key]; ls == nil {
			r.links[l.key] = &linkState{capacity: *l.cap}
			touched = append(touched, l.key)
		} else if ls.capacity != *l.cap {
			ls.capacity = *l.cap
			touched = append(touched, l.key)
		}
	}
	return touched
}

func (r *Registry) preempt(victims []*reservation, setup uint8) []string {
	var touched []string
	for _, v := range victims {
		var keys []string
		for k := range v.links {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		touched = append(touched, keys...)
		delete(r.res, ownerID(v))
		p := uint32(setup)
		r.publish(&registrypb.WatchPreemptionsResponse{Owner: v.owner, PreemptingPriority: &p, LinkKeys: keys, Reason: commonpb.Reason_REASON_PREEMPTED})
	}
	return touched
}

func ownerID(x *reservation) string { k, _ := ownerKey(x.owner); return k }

func (x *reservation) msg() *registrypb.Reservation {
	keys := make([]string, 0, len(x.links))
	for k := range x.links {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := &registrypb.Reservation{Owner: x.owner, SetupPriority: uint32(x.setup), HoldPriority: uint32(x.hold), Revision: x.revision, LastChangedBy: x.lastChangedBy}
	for _, k := range keys {
		out.Links = append(out.Links, &registrypb.LinkBandwidth{LinkKey: k, BandwidthBps: x.links[k]})
	}
	return out
}

func refusal(s []*registrypb.LinkShortfall) *registrypb.Refusal {
	sort.Slice(s, func(i, j int) bool { return s[i].LinkKey < s[j].LinkKey })
	return &registrypb.Refusal{Shortfalls: s}
}

// Reserve implements client.Registry.
func (a *Agent) Reserve(_ context.Context, req *registrypb.ReserveRequest) (*registrypb.ReserveResponse, error) {
	r := a.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.begin("Reserve"); err != nil {
		return nil, err
	}
	id, err := ownerKey(req.GetOwner())
	if err != nil {
		return nil, err
	}
	links, err := validateLinks(req.GetLinks())
	if err != nil {
		return nil, err
	}
	setup, hold := req.GetSetupPriority(), req.GetHoldPriority()
	if setup > maxPriority || hold > maxPriority || hold > setup {
		return nil, caller.Invalid("priorities run from 0 to 7 and hold must not be weaker than setup")
	}
	if req.StartTime != nil {
		return nil, caller.Failure(codes.Unimplemented, commonpb.Reason_REASON_UNIMPLEMENTED, "scheduled reservations are not implemented: leave start_time unset")
	}
	if _, held := r.res[id]; held {
		return nil, caller.Failure(codes.AlreadyExists, commonpb.Reason_REASON_INVALID_REQUEST, "the owner already holds a reservation; use Resize or Move")
	}
	touched := r.report(links)
	short, victims := r.plan(uint8(setup), links, nil)
	if len(short) > 0 {
		r.notifyAvailable(touched)
		return &registrypb.ReserveResponse{Outcome: &registrypb.ReserveResponse_Refusal{Refusal: refusal(short)}}, nil
	}
	touched = append(touched, r.preempt(victims, uint8(setup))...)
	r.seq++
	x := &reservation{owner: req.GetOwner(), links: map[string]uint64{}, setup: uint8(setup), hold: uint8(hold), id: r.seq, revision: 1, lastChangedBy: a.name}
	for _, l := range links {
		x.links[l.key] = l.bps
		touched = append(touched, l.key)
	}
	r.res[id] = x
	r.notifyAvailable(touched)
	return &registrypb.ReserveResponse{Outcome: &registrypb.ReserveResponse_Reservation{Reservation: x.msg()}}, nil
}

func (a *Agent) change(method string, owner *commonpb.ReservationOwner, links []*registrypb.LinkBandwidth, move bool) (*reservation, []*registrypb.LinkShortfall, error) {
	r := a.r
	if err := r.begin(method); err != nil {
		return nil, nil, err
	}
	id, err := ownerKey(owner)
	if err != nil {
		return nil, nil, err
	}
	want, err := validateLinks(links)
	if err != nil {
		return nil, nil, err
	}
	x := r.res[id]
	if x == nil {
		return nil, nil, caller.Failure(codes.NotFound, commonpb.Reason_REASON_INVALID_REQUEST, "the owner holds no reservation")
	}
	if !move {
		if len(want) != len(x.links) {
			return nil, nil, caller.Invalid("Resize names exactly the reservation's links; Move changes which links")
		}
		for _, w := range want {
			if _, ok := x.links[w.key]; !ok {
				return nil, nil, caller.Invalid("Resize names exactly the reservation's links; Move changes which links")
			}
		}
	}
	touched := r.report(want)
	short, victims := r.plan(x.setup, want, x)
	if len(short) > 0 {
		r.notifyAvailable(touched)
		return nil, short, nil
	}
	touched = append(touched, r.preempt(victims, x.setup)...)
	for k := range x.links {
		touched = append(touched, k)
	}
	x.links = map[string]uint64{}
	for _, w := range want {
		x.links[w.key] = w.bps
		touched = append(touched, w.key)
	}
	x.revision++
	x.lastChangedBy = a.name
	r.notifyAvailable(touched)
	return x, nil, nil
}

// Resize implements client.Registry.
func (a *Agent) Resize(_ context.Context, req *registrypb.ResizeRequest) (*registrypb.ResizeResponse, error) {
	a.r.mu.Lock()
	defer a.r.mu.Unlock()
	x, short, err := a.change("Resize", req.GetOwner(), req.GetLinks(), false)
	switch {
	case err != nil:
		return nil, err
	case short != nil:
		return &registrypb.ResizeResponse{Outcome: &registrypb.ResizeResponse_Refusal{Refusal: refusal(short)}}, nil
	}
	return &registrypb.ResizeResponse{Outcome: &registrypb.ResizeResponse_Reservation{Reservation: x.msg()}}, nil
}

// Move implements client.Registry.
func (a *Agent) Move(_ context.Context, req *registrypb.MoveRequest) (*registrypb.MoveResponse, error) {
	a.r.mu.Lock()
	defer a.r.mu.Unlock()
	x, short, err := a.change("Move", req.GetOwner(), req.GetNewLinks(), true)
	switch {
	case err != nil:
		return nil, err
	case short != nil:
		return &registrypb.MoveResponse{Outcome: &registrypb.MoveResponse_Refusal{Refusal: refusal(short)}}, nil
	}
	return &registrypb.MoveResponse{Outcome: &registrypb.MoveResponse_Reservation{Reservation: x.msg()}}, nil
}

// Release implements client.Registry.
func (a *Agent) Release(_ context.Context, req *registrypb.ReleaseRequest) (*registrypb.ReleaseResponse, error) {
	r := a.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.begin("Release"); err != nil {
		return nil, err
	}
	id, err := ownerKey(req.GetOwner())
	if err != nil {
		return nil, err
	}
	if x := r.res[id]; x != nil {
		delete(r.res, id)
		var touched []string
		for k := range x.links {
			touched = append(touched, k)
		}
		r.notifyAvailable(touched)
	}
	return &registrypb.ReleaseResponse{}, nil
}

// Confirm implements client.Registry.
func (a *Agent) Confirm(_ context.Context, req *registrypb.ConfirmRequest) (*registrypb.ConfirmResponse, error) {
	r := a.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.begin("Confirm"); err != nil {
		return nil, err
	}
	out := &registrypb.ConfirmResponse{}
	seen := map[string]bool{}
	for _, o := range req.GetOwners() {
		id, err := ownerKey(o)
		if err != nil {
			return nil, err
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		if r.res[id] != nil {
			out.Confirmed = append(out.Confirmed, o)
		} else {
			out.Missing = append(out.Missing, o)
		}
	}
	return out, nil
}

// --- Groups -------------------------------------------------------------------

func groupKey(k *registrypb.AssociationKey, address string) (string, error) {
	if k.GetId() == "" || k.GetTenant() == "" || k.GetType() == commonpb.AssociationType_ASSOCIATION_TYPE_UNSPECIFIED {
		return "", caller.Invalid("the association key needs a tenant, a type and an id")
	}
	if address == "" {
		return "", caller.Invalid("agent_address is empty")
	}
	return strings.Join([]string{k.GetTenant(), k.GetType().String(), k.GetId()}, "|"), nil
}

// Designate implements client.Registry.
func (a *Agent) Designate(_ context.Context, req *registrypb.DesignateRequest) (*registrypb.DesignateResponse, error) {
	r := a.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.begin("Designate"); err != nil {
		return nil, err
	}
	k, err := groupKey(req.GetKey(), req.GetAgentAddress())
	if err != nil {
		return nil, err
	}
	d, ok := r.groups[k]
	if !ok {
		d = designation{agent: a.name, address: req.GetAgentAddress()}
		r.groups[k] = d
	}
	return &registrypb.DesignateResponse{DesignatedAgentAddress: d.address, DesignatedByCaller: d.agent == a.name && d.address == req.GetAgentAddress(),
		RenewInterval: durationpb.New(RenewInterval)}, nil
}

// Renew implements client.Registry.
func (a *Agent) Renew(_ context.Context, req *registrypb.RenewRequest) (*registrypb.RenewResponse, error) {
	r := a.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.begin("Renew"); err != nil {
		return nil, err
	}
	k, err := groupKey(req.GetKey(), req.GetAgentAddress())
	if err != nil {
		return nil, err
	}
	d, ok := r.groups[k]
	return &registrypb.RenewResponse{Held: ok && d.agent == a.name && d.address == req.GetAgentAddress()}, nil
}

// GetDesignation implements client.Registry.
func (a *Agent) GetDesignation(_ context.Context, req *registrypb.GetDesignationRequest) (*registrypb.GetDesignationResponse, error) {
	r := a.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.begin("GetDesignation"); err != nil {
		return nil, err
	}
	k, err := groupKey(req.GetKey(), "x")
	if err != nil {
		return nil, err
	}
	if d, ok := r.groups[k]; ok {
		return &registrypb.GetDesignationResponse{DesignatedAgentAddress: proto.String(d.address)}, nil
	}
	return &registrypb.GetDesignationResponse{}, nil
}

// The methods below make the Registry itself act as the agent "agent".

// Reserve implements client.Registry as the agent "agent".
func (r *Registry) Reserve(ctx context.Context, q *registrypb.ReserveRequest) (*registrypb.ReserveResponse, error) {
	return r.self().Reserve(ctx, q)
}

// Resize implements client.Registry as the agent "agent".
func (r *Registry) Resize(ctx context.Context, q *registrypb.ResizeRequest) (*registrypb.ResizeResponse, error) {
	return r.self().Resize(ctx, q)
}

// Move implements client.Registry as the agent "agent".
func (r *Registry) Move(ctx context.Context, q *registrypb.MoveRequest) (*registrypb.MoveResponse, error) {
	return r.self().Move(ctx, q)
}

// Release implements client.Registry as the agent "agent".
func (r *Registry) Release(ctx context.Context, q *registrypb.ReleaseRequest) (*registrypb.ReleaseResponse, error) {
	return r.self().Release(ctx, q)
}

// Confirm implements client.Registry as the agent "agent".
func (r *Registry) Confirm(ctx context.Context, q *registrypb.ConfirmRequest) (*registrypb.ConfirmResponse, error) {
	return r.self().Confirm(ctx, q)
}

// Designate implements client.Registry as the agent "agent".
func (r *Registry) Designate(ctx context.Context, q *registrypb.DesignateRequest) (*registrypb.DesignateResponse, error) {
	return r.self().Designate(ctx, q)
}

// Renew implements client.Registry as the agent "agent".
func (r *Registry) Renew(ctx context.Context, q *registrypb.RenewRequest) (*registrypb.RenewResponse, error) {
	return r.self().Renew(ctx, q)
}

// GetDesignation implements client.Registry as the agent "agent".
func (r *Registry) GetDesignation(ctx context.Context, q *registrypb.GetDesignationRequest) (*registrypb.GetDesignationResponse, error) {
	return r.self().GetDesignation(ctx, q)
}

// WatchAvailable implements client.Registry as the agent "agent".
func (r *Registry) WatchAvailable(ctx context.Context, f func(*registrypb.WatchAvailableResponse), re func(error)) error {
	return r.self().WatchAvailable(ctx, f, re)
}

// WatchPreemptions implements client.Registry as the agent "agent".
func (r *Registry) WatchPreemptions(ctx context.Context, f func(*registrypb.WatchPreemptionsResponse), re func(error)) error {
	return r.self().WatchPreemptions(ctx, f, re)
}
