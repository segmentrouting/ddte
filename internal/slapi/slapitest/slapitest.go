// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package slapitest is a fake IOS XR Service Layer BGP-LS topology server: for
// tests of the TE agent's Service Layer feed, and for the lab tool that stands
// in for routers where none is available. It serves SLBgplsTopoNotifStream and
// lets its owner decide what each subscription is sent and when it ends.
package slapitest

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/segmentrouting/ddte/internal/slapi"
	sl "github.com/segmentrouting/ddte/third_party/cisco-service-layer/gen/go"
)

// Server is a fake Service Layer. Each SLBgplsTopoNotifStream call becomes a
// Subscription on Subscriptions, and stays open until its owner closes it or
// the client goes away.
type Server struct {
	sl.UnimplementedSLBgplsTopoServer
	subs chan *Subscription

	mu       sync.Mutex
	username string
	password string
	reject   bool
	count    atomic.Int64
}

// New returns a Server that accepts any subscription.
func New() *Server { return &Server{subs: make(chan *Subscription, 64)} }

// RequireLogin makes the server check the "username" and "password" call
// metadata, as IOS XR's gRPC server does, and answer UNAUTHENTICATED on a
// mismatch.
func (s *Server) RequireLogin(username, password string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.username, s.password = username, password
}

// RejectLogins makes the server answer every subscription UNAUTHENTICATED (or
// stop doing so), whatever the login.
func (s *Server) RejectLogins(reject bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reject = reject
}

// Subscriptions delivers each new subscription, after its login was accepted.
func (s *Server) Subscriptions() <-chan *Subscription { return s.subs }

// Count is the number of subscriptions accepted so far.
func (s *Server) Count() int { return int(s.count.Load()) }

// Register adds the service to a gRPC server.
func (s *Server) Register(g grpc.ServiceRegistrar) { sl.RegisterSLBgplsTopoServer(g, s) }

// SLBgplsTopoNotifStream implements the service.
func (s *Server) SLBgplsTopoNotifStream(_ *sl.SLBgplsTopoNotifReqMsg, stream grpc.ServerStreamingServer[sl.SLBgplsTopoNotifMsg]) error {
	s.mu.Lock()
	user, pass, reject := s.username, s.password, s.reject
	s.mu.Unlock()
	if reject {
		return status.Error(codes.Unauthenticated, "login refused")
	}
	if user != "" {
		md, _ := metadata.FromIncomingContext(stream.Context())
		if first(md, "username") != user || first(md, "password") != pass {
			return status.Error(codes.Unauthenticated, "login refused")
		}
	}
	sub := &Subscription{stream: stream, closed: make(chan error, 1)}
	s.count.Add(1)
	select {
	case s.subs <- sub:
	default:
		return status.Error(codes.ResourceExhausted, "nobody is taking subscriptions")
	}
	select {
	case err := <-sub.closed:
		return err
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
}

func first(md metadata.MD, k string) string {
	if v := md.Get(k); len(v) > 0 {
		return v[0]
	}
	return ""
}

// Subscription is one open SLBgplsTopoNotifStream.
type Subscription struct {
	stream grpc.ServerStreamingServer[sl.SLBgplsTopoNotifMsg]
	mu     sync.Mutex
	closed chan error
}

// Context ends when the client closes the stream or its connection.
func (u *Subscription) Context() context.Context { return u.stream.Context() }

// Send sends one message to the client.
func (u *Subscription) Send(m *sl.SLBgplsTopoNotifMsg) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.stream.Send(m)
}

// Close ends the stream with err (nil is a clean end). A second call does
// nothing.
func (u *Subscription) Close(err error) {
	select {
	case u.closed <- err:
	default:
	}
}

// Ack sends the SL_SUCCESS status that opens a subscription.
func (u *Subscription) Ack() error {
	return u.Send(&sl.SLBgplsTopoNotifMsg{Event: &sl.SLBgplsTopoNotifMsg_ErrStatus{ErrStatus: &sl.SLErrorStatus{Status: sl.SLErrorStatus_SL_SUCCESS}}})
}

// SendDump sends what a router sends when a subscription opens: the success
// status, then the first dump of recs for router (from its Start to its End).
// It returns the records after the End, which are the live changes that
// followed in the capture.
func (u *Subscription) SendDump(recs []slapi.Record, router string) (rest []slapi.Record, err error) {
	if err := u.Ack(); err != nil {
		return nil, err
	}
	in := false
	for i, r := range recs {
		if r.Router != router {
			continue
		}
		switch r.Kind {
		case slapi.KindStart:
			in = true
		case slapi.KindEnd:
			if in {
				if err := u.Send(r.Msg); err != nil {
					return nil, err
				}
				return recs[i+1:], nil
			}
		}
		if in && (r.Kind == slapi.KindStart || r.Kind == slapi.KindData) {
			if err := u.Send(r.Msg); err != nil {
				return nil, err
			}
		}
	}
	return nil, errors.New("slapitest: the capture has no complete dump for " + router)
}

// Live returns the records of router in recs that are live changes: Data
// records after the first End, in order.
func Live(recs []slapi.Record, router string) []slapi.Record {
	var out []slapi.Record
	seenEnd := false
	for _, r := range recs {
		if r.Router != router {
			continue
		}
		if r.Kind == slapi.KindEnd {
			seenEnd = true
			continue
		}
		if seenEnd && r.Kind == slapi.KindData {
			out = append(out, r)
		}
	}
	return out
}

// DropLink returns recs with the link entries between two routers (the last
// byte of their IS-IS system IDs, from to) left out of every data message, in
// both MTs and in the direction from to. A router that sends the result has
// no such link in its dump, as one that lost the adjacency would. recs is not
// changed.
func DropLink(recs []slapi.Record, from, to byte) []slapi.Record {
	out := make([]slapi.Record, len(recs))
	copy(out, recs)
	for i, r := range out {
		d := r.Msg.GetData()
		if r.Kind != slapi.KindData || d == nil {
			continue
		}
		var keep []*sl.SLBgplsTopoEntry
		for _, e := range d.GetEntries() {
			l := e.GetData().GetLink().GetLink()
			a, b := l.GetLocalNodeDescr().GetIsisNodeId().GetSystemId(), l.GetRemoteNodeDescr().GetIsisNodeId().GetSystemId()
			if len(a) == 6 && len(b) == 6 && a[5] == from && b[5] == to {
				continue
			}
			keep = append(keep, e)
		}
		out[i].Msg = &sl.SLBgplsTopoNotifMsg{Event: &sl.SLBgplsTopoNotifMsg_Data{Data: &sl.SLBgplsTopoNotif{Entries: keep}}}
	}
	return out
}
