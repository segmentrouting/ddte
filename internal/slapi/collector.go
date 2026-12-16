// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package slapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	sl "github.com/segmentrouting/dsdn/third_party/cisco-service-layer/gen/go"
)

// Sink receives every record a collector produces.
type Sink interface {
	Emit(ctx context.Context, r Record) error
}

// fatalError marks a sink failure that retrying cannot fix, such as a full
// disk under the capture file.
type fatalError struct{ error }

func (f fatalError) Unwrap() error { return f.error }

// Fatal wraps err so the collector stops instead of resubscribing.
func Fatal(err error) error { return fatalError{err} }

// Backoff bounds the wait between subscriptions.
const (
	minBackoff = time.Second
	maxBackoff = time.Minute
)

// Collector subscribes to one router and hands every message to its sinks.
type Collector struct {
	Router string
	Sub    Subscriber
	Sinks  []Sink
	Log    *slog.Logger
	// Now and Wait are injected so tests need no wall clock. Wait returns early
	// with ctx's error when ctx ends.
	Now  func() time.Time
	Wait func(ctx context.Context, d time.Duration) error
}

// Run subscribes until ctx ends or a sink fails fatally. A stream that ends
// or errors is not fatal: Run waits (exponentially longer after repeated
// failures) and subscribes again, which starts a new session.
func (c *Collector) Run(ctx context.Context) error {
	var session uint64
	backoff := minBackoff
	for {
		session++
		sawEnd, err := c.session(ctx, session)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var f fatalError
		if errors.As(err, &f) {
			return f.error
		}
		if sawEnd {
			backoff = minBackoff
		}
		c.Log.Warn("subscription ended", "router", c.Router, "session", session, "error", err, "retry_in", backoff)
		if err := c.Wait(ctx, backoff); err != nil {
			return err
		}
		if backoff *= 2; backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

// session runs one subscription. It reports whether an End marker arrived, so
// the caller knows the subscription got as far as a complete set of data.
func (c *Collector) session(ctx context.Context, session uint64) (sawEnd bool, err error) {
	var seq uint64
	emit := func(k Kind, msg *sl.SLBgplsTopoNotifMsg, reason string) error {
		seq++
		r := Record{Time: c.Now().UTC(), Router: c.Router, Session: session, Seq: seq, Kind: k, Msg: msg, Err: reason}
		for _, s := range c.Sinks {
			if err := s.Emit(ctx, r); err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
		}
		return nil
	}

	st, err := c.Sub.Subscribe(ctx)
	if err != nil {
		return false, err
	}
	defer func() {
		if cerr := st.Close(); cerr != nil {
			c.Log.Debug("closing subscription", "router", c.Router, "error", cerr)
		}
	}()
	if err := emit(KindConnect, nil, ""); err != nil {
		return false, err
	}
	for {
		msg, rerr := st.Recv()
		if rerr != nil {
			if ctx.Err() != nil {
				return sawEnd, ctx.Err()
			}
			if err := emit(KindDisconnect, nil, rerr.Error()); err != nil {
				return sawEnd, err
			}
			return sawEnd, rerr
		}
		kind, reason := classify(msg)
		switch kind {
		case "":
			c.Log.Warn("message with no event", "router", c.Router)
			continue
		case KindEnd:
			sawEnd = true
		}
		if err := emit(kind, msg, reason); err != nil {
			return sawEnd, err
		}
		if kind == KindError {
			return sawEnd, fmt.Errorf("router reported %s", reason)
		}
	}
}

// classify names a message's kind. An empty kind means it carries nothing.
func classify(m *sl.SLBgplsTopoNotifMsg) (Kind, string) {
	switch {
	case m.GetStart() != nil:
		return KindStart, ""
	case m.GetEnd() != nil:
		return KindEnd, ""
	case m.GetData() != nil:
		return KindData, ""
	case m.GetErrStatus() != nil:
		if st := m.GetErrStatus().GetStatus(); st != sl.SLErrorStatus_SL_SUCCESS {
			return KindError, st.String()
		}
		return KindStatus, ""
	}
	return "", ""
}
