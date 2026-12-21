// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	identitypb "github.com/segmentrouting/ddte/api/gen/go/ddte/identity/v1alpha1"
)

// session is one open Session stream.
type session struct {
	id        string
	principal *identitypb.Principal
	caps      *commonpb.Capabilities
	sources   []netip.Addr

	// out is the bounded queue of responses; a sender goroutine drains it.
	out  chan *endpointpb.SessionResponse
	done chan struct{} // closed by fail
	once sync.Once
	err  error

	limiter *bucket
	// started is set once a message other than Replay has been handled; a
	// Replay after that is refused.
	started bool
}

// fail ends the session with err. It is safe to call from any goroutine.
func (s *session) fail(err error) {
	s.once.Do(func() {
		s.err = err
		close(s.done)
	})
}

// send queues a response without blocking. A session whose queue is full does
// not read its stream; it is closed with UNAVAILABLE rather than letting the
// agent wait on it.
func (s *session) send(r *endpointpb.SessionResponse) bool {
	select {
	case s.out <- r:
		return true
	default:
		s.fail(status.Error(codes.Unavailable, "the session's send queue is full"))
		return false
	}
}

type recvResult struct {
	msg *endpointpb.SessionRequest
	err error
}

// Session implements endpointpb.EndpointServiceServer.
func (s *Service) Session(stream endpointpb.EndpointService_SessionServer) error {
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	caller, err := s.callerOf(ctx)
	if err != nil {
		return err
	}
	if err := s.notReady(); err != nil {
		return err
	}
	first, err := stream.Recv()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	hello := first.GetHello()
	if hello == nil {
		return status.Error(codes.InvalidArgument, "the first message must be Hello")
	}
	sess, err := s.open(ctx, caller, hello)
	if err != nil {
		return err
	}
	defer s.closeSession(sess)

	in := make(chan recvResult)
	go func() {
		for {
			m, err := stream.Recv()
			select {
			case in <- recvResult{m, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	stopSender, senderDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(senderDone)
		for {
			select {
			case r := <-sess.out:
				if err := stream.Send(r); err != nil {
					sess.fail(err)
					return
				}
			case <-stopSender:
				return
			case <-sess.done:
				return
			}
		}
	}()

	sess.send(&endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_Welcome{Welcome: &endpointpb.Welcome{
		SessionId: sess.id, HeartbeatInterval: durationpb.New(s.cfg.HeartbeatInterval),
		TopologySequence: s.g.Sequence(),
	}}})

	err = s.serve(ctx, sess, in)
	close(stopSender)
	<-senderDone
	if err == nil {
		// The client closed its side cleanly: deliver what is queued.
		for {
			select {
			case r := <-sess.out:
				if serr := stream.Send(r); serr != nil {
					return nil
				}
			default:
				return nil
			}
		}
	}
	return err
}

// serve handles messages until the client closes, the session fails or ctx ends.
func (s *Service) serve(ctx context.Context, sess *session, in <-chan recvResult) error {
	for {
		select {
		case <-sess.done:
			return sess.err
		case <-ctx.Done():
			return ctx.Err()
		case r := <-in:
			if r.err != nil {
				if errors.Is(r.err, io.EOF) {
					return nil
				}
				return r.err
			}
			if err := s.handle(ctx, sess, r.msg); err != nil {
				return err
			}
		}
	}
}

// handle processes one client message. An error ends the session.
func (s *Service) handle(ctx context.Context, sess *session, m *endpointpb.SessionRequest) error {
	if _, isReplay := m.GetPayload().(*endpointpb.SessionRequest_Replay); !isReplay {
		sess.started = true
	}
	switch p := m.GetPayload().(type) {
	case *endpointpb.SessionRequest_Hello:
		return status.Error(codes.InvalidArgument, "Hello was already received")
	case *endpointpb.SessionRequest_Replay:
		if sess.started {
			return status.Error(codes.InvalidArgument, "Replay must come straight after Hello")
		}
		sess.started = true
		res, aerr := s.replay(ctx, sess.principal, sess.caps, sess.sources, sess.id, p.Replay)
		if aerr != nil {
			return aerr.status()
		}
		sess.send(&endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_ReplayResult{ReplayResult: res}})
	case *endpointpb.SessionRequest_PathRequest:
		var resp *endpointpb.PathResponse
		if sess.limiter.allow(s.cfg.Now()) {
			resp, _ = s.requestPath(ctx, sess.principal, sess.caps, sess.sources, p.PathRequest, sess.id)
		} else {
			// Refused before any work is done; the stream stays open.
			resp = &endpointpb.PathResponse{RequestId: echoable(p.PathRequest.GetRequestId()), Outcome: &endpointpb.PathResponse_Error{Error: exhausted("too many requests").detail()}}
		}
		sess.send(&endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_PathResponse{PathResponse: resp}})
	case *endpointpb.SessionRequest_AssociationGroupRequest:
		// Association group coordination arrives with v1; the API says a v0.1 agent
		// answers this way and keeps the stream open.
		sess.send(&endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_AssociationGroupResponse{AssociationGroupResponse: &endpointpb.AssociationGroupResponse{
			RequestId: p.AssociationGroupRequest.GetRequestId(), WorkloadId: p.AssociationGroupRequest.GetWorkloadId(),
			Error: &commonpb.ErrorDetail{Reason: commonpb.Reason_REASON_UNIMPLEMENTED, Message: "association group requests are not implemented"},
		}}})
	case *endpointpb.SessionRequest_Renew:
		res, aerr := s.renew(sess.principal.GetPrincipalId(), p.Renew.GetRenewals())
		if aerr != nil {
			return aerr.status()
		}
		sess.send(&endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_RenewResult{RenewResult: res}})
	case *endpointpb.SessionRequest_Release:
		if aerr := s.release(sess.principal.GetPrincipalId(), p.Release.GetLeaseIds()); aerr != nil {
			return aerr.status()
		}
	default:
		return status.Error(codes.InvalidArgument, "the message has no payload")
	}
	return nil
}

// open validates Hello and registers the session.
func (s *Service) open(ctx context.Context, caller *identitypb.Principal, h *endpointpb.Hello) (*session, error) {
	if aerr := validateCaps(h.GetCapabilities()); aerr != nil {
		return nil, aerr.status()
	}
	declared := h.GetSourceAddresses()
	if len(declared) == 0 && s.cfg.DevMode {
		if a, ok := peerAddr(ctx); ok {
			declared = []string{a}
		}
	}
	sources, aerr := parseSources(declared)
	if aerr != nil {
		return nil, aerr.status()
	}
	if len(sources) == 0 {
		return nil, invalid("at least one source address is required").status()
	}
	// The addresses are checked against policy, never against the peer.
	if aerr := s.authorizeSession(ctx, caller, sources); aerr != nil {
		return nil, aerr.status()
	}
	sess := &session{
		id: s.newID("session-"), principal: caller, caps: cloneCaps(h.GetCapabilities()), sources: sources,
		out: make(chan *endpointpb.SessionResponse, s.cfg.QueueSize), done: make(chan struct{}),
		limiter: newBucket(s.cfg.RequestsPerSecond, s.cfg.Burst, s.cfg.Now()),
	}
	s.mu.Lock()
	s.sessions[sess.id] = sess
	s.mu.Unlock()
	return sess, nil
}

// closeSession unregisters a session and keeps its leases for a reconnect.
func (s *Service) closeSession(sess *session) {
	s.mu.Lock()
	delete(s.sessions, sess.id)
	s.mu.Unlock()
	s.leases.detach(sess.id, s.cfg.Now())
}

// peerAddr is the gRPC peer's IP address, for a dev-mode session that declares
// none. It is a convenience for development, never used to authorize.
func peerAddr(ctx context.Context) (string, bool) {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return "", false
	}
	host, _, err := net.SplitHostPort(p.Addr.String())
	if err != nil {
		return "", false
	}
	return host, true
}

// echoable is a request ID to echo in a refusal made before the request was
// validated: only one that would have passed.
func echoable(id string) string {
	if validName(id, maxIDLen) {
		return id
	}
	return ""
}
