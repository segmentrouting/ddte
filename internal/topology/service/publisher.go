// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"
)

// Bus publishes one message. msgID lets the bus drop a repeat, so a change
// published twice (a crash between publishing and marking it) arrives once.
type Bus interface {
	Publish(ctx context.Context, subject string, data []byte, msgID string) error
}

// ChangeSubject is where sequenced topology changes are published.
const ChangeSubject = "dsdn.topology.changes"

// ChangeStream is the JetStream stream that holds them.
const ChangeStream = "DSDN_TOPOLOGY"

// Publisher sends the change log to the bus: it reads what the bus has not
// confirmed, publishes it in order, and marks it published. The change log is
// the outbox, so a change is never lost between the database and the bus, and
// after a restart it resumes where it stopped.
type Publisher struct {
	store  Store
	notify *Notifier
	bus    Bus
	log    *slog.Logger
	batch  int
	poll   time.Duration
}

// NewPublisher returns a Publisher for the service's store.
func NewPublisher(s *Service, bus Bus, log *slog.Logger) *Publisher {
	return &Publisher{store: s.store, notify: s.notify, bus: bus, log: log, batch: 200, poll: s.opts.PollInterval}
}

// Run publishes until ctx ends. A failed publish stops it with an error; the
// unpublished changes stay in the log for the next run.
func (p *Publisher) Run(ctx context.Context) error {
	for {
		wake := p.notify.Wait()
		n, err := p.publishPending(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if n == p.batch {
			continue // more may be waiting
		}
		t := time.NewTimer(p.poll)
		select {
		case <-wake:
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return nil
		}
		t.Stop()
	}
}

func (p *Publisher) publishPending(ctx context.Context) (int, error) {
	changes, err := p.store.Unpublished(ctx, p.batch)
	if err != nil {
		return 0, fmt.Errorf("read unpublished changes: %w", err)
	}
	for _, c := range changes {
		b, err := proto.Marshal(c)
		if err != nil {
			return 0, err
		}
		if err := p.bus.Publish(ctx, ChangeSubject, b, strconv.FormatUint(c.Sequence, 10)); err != nil {
			return 0, fmt.Errorf("publish change %d: %w", c.Sequence, err)
		}
	}
	if len(changes) > 0 {
		if err := p.store.MarkPublished(ctx, changes[len(changes)-1].Sequence); err != nil {
			return 0, fmt.Errorf("mark published: %w", err)
		}
	}
	return len(changes), nil
}

// JetStreamBus publishes to JetStream and waits for each acknowledgement.
type JetStreamBus struct{ js jetstream.JetStream }

// NewJetStreamBus makes sure the change stream exists and returns a Bus for
// it. An existing stream is left as it is.
func NewJetStreamBus(ctx context.Context, js jetstream.JetStream) (*JetStreamBus, error) {
	if _, err := js.Stream(ctx, ChangeStream); errors.Is(err, jetstream.ErrStreamNotFound) {
		_, err = js.CreateStream(ctx, jetstream.StreamConfig{
			Name:     ChangeStream,
			Subjects: []string{ChangeSubject},
			MaxAge:   24 * time.Hour,
		})
		if err != nil {
			return nil, fmt.Errorf("create stream %s: %w", ChangeStream, err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("look up stream %s: %w", ChangeStream, err)
	}
	return &JetStreamBus{js: js}, nil
}

// Publish implements Bus.
func (b *JetStreamBus) Publish(ctx context.Context, subject string, data []byte, msgID string) error {
	_, err := b.js.Publish(ctx, subject, data, jetstream.WithMsgID(msgID))
	return err
}
