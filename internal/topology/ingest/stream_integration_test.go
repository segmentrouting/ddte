// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package ingest

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// These tests need a throwaway NATS server with JetStream, in
// DDTE_TEST_NATS_URL. They delete and create a stream named for the test, on
// subjects of its own: other packages' tests use the real GoBMP subjects on
// the same server at the same time, and two streams cannot overlap.
const natsEnv = "DDTE_TEST_NATS_URL"

func testJetStream(t *testing.T) (context.Context, jetstream.JetStream, *nats.Conn) {
	t.Helper()
	url := os.Getenv(natsEnv)
	if url == "" {
		t.Skip(natsEnv + " is not set")
	}
	nc, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	return context.Background(), js, nc
}

func resetStream(ctx context.Context, t *testing.T, js jetstream.JetStream, name string) {
	t.Helper()
	if err := js.DeleteStream(ctx, name); err != nil && !errors.Is(err, jetstream.ErrStreamNotFound) {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = js.DeleteStream(context.Background(), name) })
}

// gobmpCreates repeats what GoBMP does at start-up (pkg/nats/nats-publisher.go
// in GoBMP): add its stream, and if the name is taken, merge its subjects.
func gobmpCreates(t *testing.T, nc *nats.Conn, name, prefix string) {
	t.Helper()
	legacy, err := nc.JetStream()
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.AddStream(&nats.StreamConfig{Name: name, Subjects: []string{prefix + "parsed.*", prefix + "raw"},
		Storage: nats.FileStorage, Retention: nats.InterestPolicy, MaxMsgs: -1, MaxBytes: -1, MaxAge: 15 * time.Minute, Replicas: 1})
	if !errors.Is(err, nats.ErrStreamNameAlreadyInUse) {
		t.Fatalf("GoBMP's create of an existing stream: %v, want stream name already in use", err)
	}
}

func TestEnsureStreamKeepsMessagesWithNoConsumer(t *testing.T) {
	ctx, js, nc := testJetStream(t)
	const name, prefix = "ddteTestFeedKeeps", "ddtetest.keeps."
	resetStream(ctx, t, js, name)

	if err := EnsureStream(ctx, js, name, []string{prefix + "parsed.*"}, StreamLimits{MaxAge: DefaultStreamMaxAge, MaxBytes: DefaultStreamMaxBytes}); err != nil {
		t.Fatal(err)
	}
	gobmpCreates(t, nc, name, prefix)

	// Published while no consumer exists, as when the platform is down.
	for i := 0; i < 3; i++ {
		if _, err := js.Publish(ctx, prefix+"parsed.ls_node", []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	s, err := js.Stream(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.State.Msgs != 3 {
		t.Fatalf("stream holds %d messages, want 3", info.State.Msgs)
	}
	if info.Config.Retention != jetstream.LimitsPolicy || info.Config.MaxAge != DefaultStreamMaxAge {
		t.Fatalf("retention %s, max age %s after GoBMP started", info.Config.Retention, info.Config.MaxAge)
	}

	// A consumer from the first message, as after a restart, sees all three.
	feed, err := NewJetStreamFeed(ctx, js, name, prefix+"parsed.>")
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := feed.Fetch(ctx, 10, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 {
		t.Fatalf("a new consumer read %d messages, want 3", len(msgs))
	}
}

func TestEnsureStreamRaisesAShortAge(t *testing.T) {
	ctx, js, _ := testJetStream(t)
	const name, prefix = "ddteTestFeedAge", "ddtetest.age."
	resetStream(ctx, t, js, name)
	if _, err := js.CreateStream(ctx, jetstream.StreamConfig{Name: name, Subjects: []string{prefix + "parsed.*"}, Retention: jetstream.LimitsPolicy, MaxAge: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureStream(ctx, js, name, []string{prefix + "parsed.*"}, StreamLimits{MaxAge: DefaultStreamMaxAge, MaxBytes: DefaultStreamMaxBytes}); err != nil {
		t.Fatal(err)
	}
	s, _ := js.Stream(ctx, name)
	info, _ := s.Info(ctx)
	if info.Config.MaxAge != DefaultStreamMaxAge {
		t.Fatalf("max age = %s, want %s", info.Config.MaxAge, DefaultStreamMaxAge)
	}
	if info.Config.MaxBytes != DefaultStreamMaxBytes {
		t.Fatalf("max bytes = %d, want %d", info.Config.MaxBytes, DefaultStreamMaxBytes)
	}
}

func TestEnsureStreamKeepsAnOperatorSizeLimit(t *testing.T) {
	ctx, js, _ := testJetStream(t)
	const name, prefix = "ddteTestFeedBytes", "ddtetest.bytes."
	resetStream(ctx, t, js, name)
	const operator = 64 << 20
	if _, err := js.CreateStream(ctx, jetstream.StreamConfig{Name: name, Subjects: []string{prefix + "parsed.*"}, Retention: jetstream.LimitsPolicy, MaxAge: DefaultStreamMaxAge, MaxBytes: operator}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureStream(ctx, js, name, []string{prefix + "parsed.*"}, StreamLimits{MaxAge: DefaultStreamMaxAge, MaxBytes: DefaultStreamMaxBytes}); err != nil {
		t.Fatal(err)
	}
	s, _ := js.Stream(ctx, name)
	info, _ := s.Info(ctx)
	if info.Config.MaxBytes != operator {
		t.Fatalf("max bytes = %d, want the operator's %d", info.Config.MaxBytes, operator)
	}
}

func TestEnsureStreamRecreatesAnEmptyStreamGoBMPMade(t *testing.T) {
	ctx, js, _ := testJetStream(t)
	const name, prefix = "ddteTestFeedEmpty", "ddtetest.empty."
	resetStream(ctx, t, js, name)
	// GoBMP started first.
	if _, err := js.CreateStream(ctx, jetstream.StreamConfig{Name: name, Subjects: []string{prefix + "parsed.*", prefix + "raw"}, Retention: jetstream.InterestPolicy, MaxAge: 15 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureStream(ctx, js, name, []string{prefix + "parsed.*"}, StreamLimits{MaxAge: DefaultStreamMaxAge, MaxBytes: DefaultStreamMaxBytes}); err != nil {
		t.Fatal(err)
	}
	s, _ := js.Stream(ctx, name)
	info, _ := s.Info(ctx)
	if info.Config.Retention != jetstream.LimitsPolicy || info.Config.MaxAge != DefaultStreamMaxAge {
		t.Fatalf("retention %s, max age %s", info.Config.Retention, info.Config.MaxAge)
	}
	if len(info.Config.Subjects) != 2 {
		t.Fatalf("subjects = %v, want GoBMP's two kept", info.Config.Subjects)
	}
}

func TestEnsureStreamRefusesGoBMPsStreamWithMessages(t *testing.T) {
	ctx, js, _ := testJetStream(t)
	const name, prefix = "ddteTestFeedInterest", "ddtetest.interest."
	resetStream(ctx, t, js, name)
	if _, err := js.CreateStream(ctx, jetstream.StreamConfig{Name: name, Subjects: []string{prefix + "parsed.*"}, Retention: jetstream.InterestPolicy, MaxAge: 15 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	// An interested consumer keeps the message.
	if _, err := js.CreateOrUpdateConsumer(ctx, name, jetstream.ConsumerConfig{Durable: "reader", AckPolicy: jetstream.AckExplicitPolicy}); err != nil {
		t.Fatal(err)
	}
	if _, err := js.Publish(ctx, prefix+"parsed.ls_node", []byte("x")); err != nil {
		t.Fatal(err)
	}
	err := EnsureStream(ctx, js, name, []string{prefix + "parsed.*"}, StreamLimits{MaxAge: DefaultStreamMaxAge, MaxBytes: DefaultStreamMaxBytes})
	if !errors.Is(err, ErrWrongRetention) {
		t.Fatalf("err = %v, want ErrWrongRetention", err)
	}
}
