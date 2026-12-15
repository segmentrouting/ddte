// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package replay

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// GoBMP publishes to a JetStream stream with these names. The replay uses the
// same ones so a consumer bound to the stream sees no difference.
const (
	StreamName    = "goBMP"
	StreamSubject = "gobmp.>"
)

// NATSOptions say how to reach NATS.
type NATSOptions struct {
	URL string
	// TLS, if set, secures the connection. Without it the connection is
	// plaintext, which is for loopback development only.
	TLS *tls.Config
	// Timeout bounds connecting and each publish acknowledgement.
	Timeout time.Duration
}

// NATSPublisher publishes through JetStream and waits for each message's
// acknowledgement. Core NATS would drop messages for a subscriber that falls
// behind, which would make a replay silently incomplete.
type NATSPublisher struct {
	conn *nats.Conn
	js   jetstream.JetStream
}

// DialNATS connects and makes sure the goBMP stream exists. An existing stream
// is left as it is, so a real GoBMP deployment's settings are not overwritten.
func DialNATS(ctx context.Context, o NATSOptions) (*NATSPublisher, error) {
	opts := []nats.Option{nats.Name("dsdn-replay"), nats.Timeout(o.Timeout)}
	if o.TLS != nil {
		opts = append(opts, nats.Secure(o.TLS))
	}
	conn, err := nats.Connect(o.URL, opts...)
	if err != nil {
		return nil, fmt.Errorf("connecting to NATS: %w", err)
	}
	js, err := jetstream.New(conn)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("opening JetStream: %w", err)
	}
	if _, err := js.Stream(ctx, StreamName); errors.Is(err, jetstream.ErrStreamNotFound) {
		_, err = js.CreateStream(ctx, jetstream.StreamConfig{
			Name:     StreamName,
			Subjects: []string{StreamSubject},
		})
		if err != nil {
			conn.Close()
			return nil, fmt.Errorf("creating stream %s: %w", StreamName, err)
		}
	} else if err != nil {
		conn.Close()
		return nil, fmt.Errorf("looking up stream %s: %w", StreamName, err)
	}
	return &NATSPublisher{conn: conn, js: js}, nil
}

// Publish sends one message and waits for the stream to acknowledge it.
func (p *NATSPublisher) Publish(ctx context.Context, subject string, data []byte) error {
	_, err := p.js.Publish(ctx, subject, data)
	return err
}

// Close drains pending work and closes the connection.
func (p *NATSPublisher) Close() error { return p.conn.Drain() }
