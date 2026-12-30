// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package slfeed

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/segmentrouting/ddte/internal/slapi"
	sl "github.com/segmentrouting/ddte/third_party/cisco-service-layer/gen/go"
)

// worker keeps one router's subscription: it opens it, reads it, reopens it
// when it fails (after a wait that grows while it keeps failing) and on the
// periodic resubscribe, and reports each of those as an event. It never
// touches the decoder, which belongs to the feed's one goroutine.
type worker struct {
	f      *Feed
	r      Router
	events chan<- event
}

func (w *worker) emit(ctx context.Context, e event) bool {
	e.router = w.r.Name
	select {
	case w.events <- e:
		return true
	case <-ctx.Done():
		return false
	}
}

func (w *worker) subscriber() slapi.Subscriber {
	if w.f.cfg.Subscriber != nil {
		return w.f.cfg.Subscriber(w.r)
	}
	return slapi.GRPCSubscriber{
		Addr: w.r.Addr, TLS: w.r.TLS, Username: w.r.Username, Password: w.r.Password,
		KeepaliveTime: w.f.cfg.KeepaliveTime, KeepaliveTimeout: w.f.cfg.KeepaliveTimeout, Dial: w.r.Dial,
	}
}

// wait sleeps for d on the feed's clock, and reports whether to go on.
func (w *worker) wait(ctx context.Context, d time.Duration) bool {
	select {
	case <-w.f.clk.After(d):
		return true
	case <-ctx.Done():
		return false
	}
}

// failure is the event for a subscription that ended in err: a refused login
// is told from any other failure, and both are retried the same way.
func failure(err error) event {
	if status.Code(err) == codes.Unauthenticated {
		return event{kind: evAuthFailed, err: err}
	}
	return event{kind: evDisconnected, err: err}
}

func (w *worker) run(ctx context.Context) {
	sub := w.subscriber()
	backoff := minBackoff
	for ctx.Err() == nil {
		st, err := sub.Subscribe(ctx)
		if err != nil {
			if ctx.Err() != nil || !w.emit(ctx, failure(err)) || !w.wait(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}
		if !w.emit(ctx, event{kind: evConnected}) {
			_ = st.Close()
			return
		}
		sawEnd, err := w.read(ctx, st)
		_ = st.Close()
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			// The periodic resubscribe: not a failure, so no wait and no loss.
			if !w.emit(ctx, event{kind: evRefresh}) {
				return
			}
			backoff = minBackoff
			continue
		}
		if sawEnd {
			backoff = minBackoff
		}
		if !w.emit(ctx, failure(err)) || !w.wait(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

type received struct {
	msg *sl.SLBgplsTopoNotifMsg
	err error
}

// read delivers a stream's messages as events until it fails (the error), the
// resubscribe time comes (nil) or ctx ends.
func (w *worker) read(ctx context.Context, st slapi.Stream) (sawEnd bool, err error) {
	rx := make(chan received)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			m, err := st.Recv()
			select {
			case rx <- received{m, err}:
			case <-stop:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	resubscribe := w.f.clk.After(w.f.cfg.Resubscribe)
	for {
		select {
		case r := <-rx:
			if r.err != nil {
				return sawEnd, r.err
			}
			switch {
			case r.msg.GetEnd() != nil:
				sawEnd = true
			case r.msg.GetErrStatus() != nil:
				if s := r.msg.GetErrStatus().GetStatus(); s != sl.SLErrorStatus_SL_SUCCESS {
					return sawEnd, status.Errorf(codes.Unavailable, "the router reported %s", s)
				}
				continue // the acknowledgement that opens a subscription
			}
			if !w.emit(ctx, event{kind: evMessage, msg: r.msg}) {
				return sawEnd, ctx.Err()
			}
		case <-resubscribe:
			return sawEnd, nil
		case <-ctx.Done():
			return sawEnd, ctx.Err()
		}
	}
}
