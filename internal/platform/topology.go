// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package platform

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/segmentrouting/ddte/internal/dataset"
	"github.com/segmentrouting/ddte/internal/operator"
	"github.com/segmentrouting/ddte/internal/topology/gobmp"
	"github.com/segmentrouting/ddte/internal/topology/ingest"
	"github.com/segmentrouting/ddte/internal/topology/service"
	"github.com/segmentrouting/ddte/internal/topology/store"
)

// topologyParts is the topology service and the loops that feed and drain it.
type topologyParts struct {
	svc     *service.Service
	runners []func(context.Context) error
	closers []func()
}

func (t *topologyParts) close() {
	for i := len(t.closers) - 1; i >= 0; i-- {
		t.closers[i]()
	}
}

// buildTopology opens the store and, if a bus is configured, connects the
// GoBMP ingest and the change publisher. The caller runs the returned loops.
func buildTopology(ctx context.Context, cfg Config, log *slog.Logger) (*topologyParts, error) {
	st, err := store.Open(ctx, store.Options{DSN: cfg.PostgresDSN, Schema: cfg.PostgresSchema})
	if err != nil {
		return nil, fmt.Errorf("open topology store: %w", err)
	}
	t := &topologyParts{svc: service.New(st, log, service.Options{}), closers: []func(){st.Close}}
	t.runners = append(t.runners, func(ctx context.Context) error {
		return t.svc.RunRetention(ctx, cfg.ChangeLogRetention, time.Minute, time.Now)
	})
	if cfg.NATSURL == "" {
		log.Info("no nats-url: serving the topology the store holds, not ingesting")
		return t, nil
	}

	tlsCfg, err := cfg.NATS().TLSConfig()
	if err != nil {
		t.close()
		return nil, err
	}
	if tlsCfg == nil {
		log.Warn("NATS connection is plaintext; this is for loopback development only")
	}
	opts := []nats.Option{nats.Name("ddte-platform"), nats.Timeout(10 * time.Second)}
	if tlsCfg != nil {
		opts = append(opts, nats.Secure(tlsCfg))
	}
	conn, err := nats.Connect(cfg.NATSURL, opts...)
	if err != nil {
		t.close()
		return nil, fmt.Errorf("connect to NATS: %w", err)
	}
	t.closers = append(t.closers, func() { _ = conn.Drain() }) // best effort at shutdown
	js, err := jetstream.New(conn)
	if err != nil {
		t.close()
		return nil, fmt.Errorf("open JetStream: %w", err)
	}
	// Create the stream before GoBMP does, so its retention is ours.
	if err := ingest.EnsureStream(ctx, js, cfg.NATSStream, []string{dataset.SubjectPrefix + "*"}, cfg.NATSStreamMaxAge); err != nil {
		t.close()
		return nil, err
	}
	feed, err := ingest.NewJetStreamFeed(ctx, js, cfg.NATSStream, dataset.SubjectPrefix+">")
	if err != nil {
		t.close()
		return nil, err
	}
	bus, err := service.NewJetStreamBus(ctx, js)
	if err != nil {
		t.close()
		return nil, err
	}
	ing := ingest.New(feed, gobmp.New(log, gobmp.WithSourceTimers(cfg.SourceHoldDown, cfg.SourceSweepWindow)), t.svc, log, ingest.Options{})
	pub := service.NewPublisher(t.svc, bus, log)
	t.runners = append(t.runners, ing.Run, pub.Run)
	return t, nil
}

// valueSink adapts the topology service to the operator API.
type valueSink struct{ svc *service.Service }

func (v valueSink) SetValues(ctx context.Context, as []operator.Assignment) (applied, pending uint32, err error) {
	sa := make([]store.Assignment, len(as))
	for i, a := range as {
		sa[i] = store.Assignment{ElementKey: a.ElementKey, Attribute: a.Attribute, Value: a.Value}
	}
	return v.svc.SetValues(ctx, sa)
}
