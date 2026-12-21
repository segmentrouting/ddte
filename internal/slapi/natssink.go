// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package slapi

import (
	"context"
	"crypto/tls"
	"fmt"
	"strconv"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"

	"github.com/segmentrouting/dsdn/internal/natsconn"
)

// The JetStream stream the collector publishes to. It is separate from
// GoBMP's so neither feed can disturb the other's retention.
const (
	StreamName    = "slapi"
	StreamSubject = "slapi.>"
)

// Header names on every published message.
const (
	HeaderRouter     = "Dsdn-Router"
	HeaderSession    = "Dsdn-Session"
	HeaderSeq        = "Dsdn-Seq"
	HeaderObservedAt = "Dsdn-Observed-At"
)

// Subject is the NATS subject for a router's records of one kind.
func Subject(router string, k Kind) string { return "slapi." + router + "." + string(k) }

// MsgPublisher publishes one NATS message and waits for the acknowledgement.
type MsgPublisher interface {
	PublishMsg(ctx context.Context, m *nats.Msg) error
}

// NATSSink publishes start, data and end records. A data record larger than
// MaxBytes is split into several messages sharing the record's headers.
type NATSSink struct {
	Pub      MsgPublisher
	MaxBytes int
}

// Emit publishes r if its kind is published; other kinds are ignored.
func (n NATSSink) Emit(ctx context.Context, r Record) error {
	if !r.Kind.Published() {
		return nil
	}
	for _, m := range split(r.Msg, n.MaxBytes) {
		payload, err := proto.Marshal(m)
		if err != nil {
			return fmt.Errorf("encoding message: %w", err)
		}
		msg := nats.NewMsg(Subject(r.Router, r.Kind))
		msg.Data = payload
		msg.Header.Set(HeaderRouter, r.Router)
		msg.Header.Set(HeaderSession, strconv.FormatUint(r.Session, 10))
		msg.Header.Set(HeaderSeq, strconv.FormatUint(r.Seq, 10))
		msg.Header.Set(HeaderObservedAt, r.Time.UTC().Format(time.RFC3339Nano))
		if err := n.Pub.PublishMsg(ctx, msg); err != nil {
			return fmt.Errorf("publishing to %s: %w", msg.Subject, err)
		}
	}
	return nil
}

// JetStreamPublisher publishes through JetStream, so a slow consumer cannot
// make the collector lose messages silently.
type JetStreamPublisher struct {
	conn *nats.Conn
	js   jetstream.JetStream
}

// DialNATS connects and makes sure the stream exists. tlsCfg nil means
// plaintext, which natsconn allows only on loopback.
func DialNATS(ctx context.Context, url string, tlsCfg *tls.Config, timeout time.Duration) (*JetStreamPublisher, error) {
	opts := []nats.Option{nats.Name("dsdn-collector-slapi"), nats.Timeout(timeout)}
	if tlsCfg != nil {
		opts = append(opts, nats.Secure(tlsCfg))
	}
	conn, err := nats.Connect(url, opts...)
	if err != nil {
		return nil, fmt.Errorf("connecting to NATS: %w", err)
	}
	js, err := jetstream.New(conn)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("opening JetStream: %w", err)
	}
	if err := natsconn.EnsureStream(ctx, js, StreamName, []string{StreamSubject}); err != nil {
		conn.Close()
		return nil, err
	}
	return &JetStreamPublisher{conn: conn, js: js}, nil
}

// PublishMsg publishes m and waits for the stream's acknowledgement.
func (p *JetStreamPublisher) PublishMsg(ctx context.Context, m *nats.Msg) error {
	_, err := p.js.PublishMsg(ctx, m)
	return err
}

// Close drains pending work and closes the connection.
func (p *JetStreamPublisher) Close() error { return p.conn.Drain() }
