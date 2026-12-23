// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package ingest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// ErrWrongRetention is returned when the feed's stream exists with a
// retention policy other than limits and holds messages. JetStream cannot
// change a stream's retention policy, so the stream has to be deleted and
// created again, and that would lose the messages.
var ErrWrongRetention = errors.New("feed stream has the wrong retention policy")

// DefaultStreamMaxAge is how long the platform keeps GoBMP messages in the
// feed stream. The topology service replays the whole stream on every start,
// so the stream must hold the messages that define the topology for at least
// as long as the platform may be down.
const DefaultStreamMaxAge = 7 * 24 * time.Hour

// streamAction is what EnsureStream does about an existing stream.
type streamAction int

const (
	actionNone streamAction = iota
	actionRaiseMaxAge
	actionRecreate
)

// planStream decides what an existing stream needs. GoBMP creates its stream
// with interest retention and a 15 minute maximum age when it finds none: it
// then drops every message nobody is reading at that moment and deletes the
// rest once read, so a restarted platform would have nothing to replay. That
// happens when GoBMP starts before the platform. An empty stream of that kind
// is created again with limits retention; one that holds messages is not
// deleted behind the operator's back.
func planStream(cfg jetstream.StreamConfig, msgs uint64, maxAge time.Duration) (streamAction, error) {
	if cfg.Retention != jetstream.LimitsPolicy {
		if msgs == 0 {
			return actionRecreate, nil
		}
		return actionNone, fmt.Errorf("%w: stream %s uses %s retention and holds %d messages; delete it so the platform can create it with limits retention (the messages are lost)", ErrWrongRetention, cfg.Name, cfg.Retention, msgs)
	}
	if cfg.MaxAge != 0 && cfg.MaxAge < maxAge {
		return actionRaiseMaxAge, nil
	}
	return actionNone, nil
}

// EnsureStream makes sure the feed stream exists and keeps what the platform
// replays. It creates the stream with limits retention and maxAge before GoBMP
// does. When GoBMP then starts, it finds the stream, adds its own subjects and
// leaves the retention alone. An existing stream with limits retention keeps
// its settings, except that a maximum age below maxAge is raised to it. An
// existing empty stream with another retention policy, which GoBMP creates
// when it starts first, is created again with limits retention and the same
// subjects; a non-empty one is an error (ErrWrongRetention).
func EnsureStream(ctx context.Context, js jetstream.JetStream, name string, subjects []string, maxAge time.Duration) error {
	s, err := js.Stream(ctx, name)
	switch {
	case errors.Is(err, jetstream.ErrStreamNotFound):
		_, err := js.CreateStream(ctx, jetstream.StreamConfig{
			Name:      name,
			Subjects:  subjects,
			Retention: jetstream.LimitsPolicy,
			Storage:   jetstream.FileStorage,
			MaxAge:    maxAge,
		})
		if err != nil {
			return fmt.Errorf("create stream %s: %w", name, err)
		}
		return nil
	case err != nil:
		return fmt.Errorf("look up stream %s: %w", name, err)
	}
	info, err := s.Info(ctx)
	if err != nil {
		return fmt.Errorf("read stream %s: %w", name, err)
	}
	cfg := info.Config
	act, err := planStream(cfg, info.State.Msgs, maxAge)
	if err != nil {
		return err
	}
	switch act {
	case actionRaiseMaxAge:
		cfg.MaxAge = maxAge
		if _, err := js.UpdateStream(ctx, cfg); err != nil {
			return fmt.Errorf("raise the maximum message age of stream %s: %w", name, err)
		}
	case actionRecreate:
		if err := js.DeleteStream(ctx, name); err != nil {
			return fmt.Errorf("delete the empty stream %s to create it again: %w", name, err)
		}
		return EnsureStream(ctx, js, name, union(cfg.Subjects, subjects), maxAge)
	}
	return nil
}

// union lists the subjects of a, then those of b that a lacks.
func union(a, b []string) []string {
	out := append([]string(nil), a...)
	for _, s := range b {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
