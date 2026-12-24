// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package ingest

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeFeed hands out its messages in fetches of at most limit, then blocks until
// the context ends, like a feed with nothing new.
type fakeFeed struct{ msgs []FeedMessage }

func (f *fakeFeed) Fetch(ctx context.Context, limit int, _ time.Duration) ([]FeedMessage, error) {
	if len(f.msgs) == 0 {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	n := min(limit, len(f.msgs))
	out := f.msgs[:n]
	f.msgs = f.msgs[n:]
	for i := range out {
		out[i].Pending = uint64(len(f.msgs))
	}
	return out, nil
}

// fakeAdapter records how it was driven. Payload "bad" is rejected.
type fakeAdapter struct {
	calls   []string
	applied []string
	batches [][]string
}

func (a *fakeAdapter) Apply(m topology.Message) ([]topology.Change, error) {
	if string(m.Payload) == "bad" {
		return nil, errors.New("bad payload")
	}
	a.calls = append(a.calls, "apply")
	a.applied = append(a.applied, m.Topic+":"+string(m.Payload))
	return []topology.Change{{Op: topologypb.ChangeOp_CHANGE_OP_UPSERT, Source: string(m.Payload)}}, nil
}

func (a *fakeAdapter) ApplyBatch(ms []topology.Message) ([]topology.Change, error) {
	a.calls = append(a.calls, "batch")
	var cs []topology.Change
	var names []string
	for _, m := range ms {
		names = append(names, m.Topic+":"+string(m.Payload))
		if string(m.Payload) == "bad" {
			return cs, errors.New("bad payload")
		}
		cs = append(cs, topology.Change{Source: string(m.Payload)})
	}
	a.batches = append(a.batches, names)
	return cs, nil
}

func (a *fakeAdapter) Begin() { a.calls = append(a.calls, "begin") }
func (a *fakeAdapter) End() []topology.Change {
	a.calls = append(a.calls, "end")
	return []topology.Change{{Source: "net"}}
}
func (a *fakeAdapter) Elements() []*topologypb.Element { return nil }

type fakeSink struct {
	writes [][]string
	err    error
	onLast func() // called after each write
}

func (s *fakeSink) Apply(_ context.Context, cs []topology.Change) ([]*topologypb.TopologyChange, error) {
	if s.err != nil {
		return nil, s.err
	}
	var names []string
	for _, c := range cs {
		names = append(names, c.Source)
	}
	s.writes = append(s.writes, names)
	if s.onLast != nil {
		s.onLast()
	}
	return nil, nil
}

func msg(topic, payload string) FeedMessage {
	return FeedMessage{Subject: "gobmp.parsed." + topic, Data: []byte(payload)}
}

func TestCatchUpWritesOneNetChangeThenReady(t *testing.T) {
	feed := &fakeFeed{msgs: []FeedMessage{msg("ls_node", "1"), msg("ls_node", "2"), msg("ls_link", "3"), msg("ls_link", "4"), msg("ls_node", "5")}}
	ad := &fakeAdapter{}
	sink := &fakeSink{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	in := New(feed, ad, sink, quiet, Options{BatchSize: 2})
	done := make(chan error, 1)
	go func() { done <- in.Run(ctx) }()

	<-in.Ready()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v", err)
	}
	// Five messages over three fetches become one begin/end bracket and one write.
	if got := strings.Join(ad.calls, ","); got != "begin,apply,apply,apply,apply,apply,end" {
		t.Fatalf("adapter calls = %s", got)
	}
	if len(sink.writes) != 1 || len(sink.writes[0]) != 1 || sink.writes[0][0] != "net" {
		t.Fatalf("writes = %v, want one net change", sink.writes)
	}
}

func TestEmptyFeedBecomesReady(t *testing.T) {
	ad := &fakeAdapter{}
	sink := &fakeSink{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	in := New(emptyFetchFeed{}, ad, sink, quiet, Options{})
	done := make(chan error, 1)
	go func() { done <- in.Run(ctx) }()
	<-in.Ready()
	cancel()
	stopped(t, done)
	if len(sink.writes) != 1 { // End() always returns the net change in the fake
		t.Fatalf("writes = %v", sink.writes)
	}
}

type emptyFetchFeed struct{}

func (emptyFetchFeed) Fetch(ctx context.Context, _ int, _ time.Duration) ([]FeedMessage, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, nil
}

func TestLiveMessagesApplyAsBatches(t *testing.T) {
	ad := &fakeAdapter{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := &fakeSink{}
	sink.onLast = func() {
		if len(sink.writes) == 2 {
			cancel()
		}
	}
	// One caught-up fetch, then live messages: the first fetch is the replay
	// (pending 0), the second is live.
	scripted := &scriptFeed{steps: [][]FeedMessage{
		{msg("ls_node", "1")},
		{msg("ls_node", "2"), msg("ls_link", "3")},
	}}
	in := New(scripted, ad, sink, quiet, Options{})
	if err := in.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v", err)
	}
	if len(ad.batches) != 1 || len(ad.batches[0]) != 2 {
		t.Fatalf("batches = %v, want one batch of two live messages", ad.batches)
	}
	if len(sink.writes) != 2 || len(sink.writes[1]) != 2 {
		t.Fatalf("writes = %v", sink.writes)
	}
}

// scriptFeed returns one scripted fetch per call, each with nothing pending,
// then blocks.
type scriptFeed struct{ steps [][]FeedMessage }

func (f *scriptFeed) Fetch(ctx context.Context, _ int, _ time.Duration) ([]FeedMessage, error) {
	if len(f.steps) == 0 {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	s := f.steps[0]
	f.steps = f.steps[1:]
	return s, nil
}

func TestRejectedMessageIsSkipped(t *testing.T) {
	feed := &scriptFeed{steps: [][]FeedMessage{
		{msg("ls_node", "1"), msg("ls_node", "bad"), msg("ls_node", "2")},
	}}
	ad := &fakeAdapter{}
	sink := &fakeSink{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	in := New(feed, ad, sink, quiet, Options{})
	done := make(chan error, 1)
	go func() { done <- in.Run(ctx) }()
	<-in.Ready()
	cancel()
	stopped(t, done)
	if got := strings.Join(ad.applied, ","); got != "ls_node:1,ls_node:2" {
		t.Fatalf("applied = %s, want the good messages around the bad one", got)
	}
}

func TestOtherSubjectsAreIgnoredByTheAdapter(t *testing.T) {
	feed := &scriptFeed{steps: [][]FeedMessage{{{Subject: "other.thing", Data: []byte("x")}}}}
	ad := &fakeAdapter{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	in := New(feed, ad, &fakeSink{}, quiet, Options{})
	done := make(chan error, 1)
	go func() { done <- in.Run(ctx) }()
	<-in.Ready()
	cancel()
	stopped(t, done)
	if len(ad.applied) != 1 || ad.applied[0] != ":" {
		t.Fatalf("applied = %v, want the message handed over with an empty topic and no payload", ad.applied)
	}
}

func TestSinkFailureIsFatal(t *testing.T) {
	boom := errors.New("database is down")
	feed := &scriptFeed{steps: [][]FeedMessage{{msg("ls_node", "1")}}}
	in := New(feed, &fakeAdapter{}, &fakeSink{err: boom}, quiet, Options{})
	err := in.Run(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("Run = %v, want the sink error", err)
	}
	select {
	case <-in.Ready():
		t.Fatal("Ready closed although the replay was never written")
	default:
	}
}

func TestFeedFailureIsFatal(t *testing.T) {
	boom := errors.New("connection lost")
	in := New(errFeed{boom}, &fakeAdapter{}, &fakeSink{}, quiet, Options{})
	if err := in.Run(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("Run = %v", err)
	}
}

type errFeed struct{ err error }

func (f errFeed) Fetch(context.Context, int, time.Duration) ([]FeedMessage, error) {
	return nil, f.err
}

// stopped waits for Run to end and checks it ended because of the cancel.
func stopped(t *testing.T, done <-chan error) {
	t.Helper()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
}

// expiringAdapter is a fakeAdapter whose sources run on timers.
type expiringAdapter struct {
	fakeAdapter
	nows []time.Time
}

func (a *expiringAdapter) Expire(now time.Time) []topology.Change {
	a.nows = append(a.nows, now)
	return []topology.Change{{Source: "expired"}}
}

func TestExpireRunsEvenWhenNoMessagesArrive(t *testing.T) {
	ad := &expiringAdapter{}
	var wrote = make(chan struct{}, 1)
	sink := &fakeSink{}
	sink.onLast = func() {
		if len(sink.writes) >= 2 { // the catch-up write, then an expiry write
			select {
			case wrote <- struct{}{}:
			default:
			}
		}
	}
	at := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	in := New(emptyFetchFeed{}, ad, sink, quiet, Options{Now: func() time.Time { return at }})
	done := make(chan error, 1)
	go func() { done <- in.Run(ctx) }()
	<-wrote
	cancel()
	stopped(t, done)
	if len(ad.nows) == 0 || !ad.nows[0].Equal(at) {
		t.Fatalf("Expire called with %v, want the ingestor's clock %v", ad.nows, at)
	}
	if got := sink.writes[1]; len(got) != 1 || got[0] != "expired" {
		t.Fatalf("expiry write = %v", got)
	}
}
