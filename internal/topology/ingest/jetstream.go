// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package ingest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// JetStreamFeed reads a JetStream stream through an ordered consumer: an
// ephemeral consumer, with no acknowledgements, that delivers in order from
// the first message and recreates itself if it falls out of sequence. The
// ingestor keeps its own position by rebuilding on every start, so there is
// no durable consumer to manage.
type JetStreamFeed struct {
	cons jetstream.Consumer
}

// NewJetStreamFeed starts reading stream from the beginning, restricted to
// subjects matching filter.
func NewJetStreamFeed(ctx context.Context, js jetstream.JetStream, stream, filter string) (*JetStreamFeed, error) {
	if _, err := js.Stream(ctx, stream); err != nil {
		if errors.Is(err, jetstream.ErrStreamNotFound) {
			return nil, fmt.Errorf("%w: %s", ErrNoStream, stream)
		}
		return nil, fmt.Errorf("look up stream %s: %w", stream, err)
	}
	cons, err := js.OrderedConsumer(ctx, stream, jetstream.OrderedConsumerConfig{
		FilterSubjects: []string{filter},
		DeliverPolicy:  jetstream.DeliverAllPolicy,
	})
	if err != nil {
		return nil, fmt.Errorf("create consumer on %s: %w", stream, err)
	}
	return &JetStreamFeed{cons: cons}, nil
}

// Fetch implements Feed.
func (f *JetStreamFeed) Fetch(ctx context.Context, limit int, wait time.Duration) ([]FeedMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	batch, err := f.cons.Fetch(limit, jetstream.FetchMaxWait(wait))
	if err != nil {
		return nil, err
	}
	var out []FeedMessage
	for m := range batch.Messages() {
		md, err := m.Metadata()
		if err != nil {
			return nil, fmt.Errorf("message metadata: %w", err)
		}
		out = append(out, FeedMessage{Subject: m.Subject(), Data: m.Data(), Pending: md.NumPending})
	}
	if err := batch.Error(); err != nil && !errors.Is(err, jetstream.ErrNoMessages) {
		return out, err
	}
	return out, nil
}
