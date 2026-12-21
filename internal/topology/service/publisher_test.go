// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package service

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology"
	"google.golang.org/protobuf/proto"
)

type fakeBus struct {
	ids     []string
	seqs    []uint64
	subject string
	failAt  int // publish number (1-based) that fails; 0 never
	n       int
	sent    chan struct{} // if set, receives one value per published change
}

func (b *fakeBus) Publish(_ context.Context, subject string, data []byte, id string) error {
	b.n++
	if b.failAt == b.n {
		return errors.New("bus down")
	}
	var c topologypb.TopologyChange
	if err := proto.Unmarshal(data, &c); err != nil {
		return err
	}
	b.subject = subject
	b.ids = append(b.ids, id)
	b.seqs = append(b.seqs, c.Sequence)
	if b.sent != nil {
		b.sent <- struct{}{}
	}
	return nil
}

func applyN(t *testing.T, svc *Service, n int) {
	t.Helper()
	var cs []topology.Change
	for i := 0; i < n; i++ {
		cs = append(cs, upsert(nodeEl("n"+strconv.Itoa(i))))
	}
	if _, err := svc.Apply(context.Background(), cs); err != nil {
		t.Fatal(err)
	}
}

func TestPublisherPublishesInOrderAndMarks(t *testing.T) {
	st := newFakeStore()
	svc := New(st, quiet, Options{PollInterval: time.Hour})
	applyN(t, svc, 3)
	bus := &fakeBus{}
	p := NewPublisher(svc, bus, quiet)
	n, err := p.publishPending(context.Background())
	if err != nil || n != 3 {
		t.Fatalf("published %d, %v", n, err)
	}
	if !equal(bus.seqs, []uint64{1, 2, 3}) || bus.ids[0] != "1" || bus.subject != ChangeSubject {
		t.Fatalf("bus got %v ids %v on %q", bus.seqs, bus.ids, bus.subject)
	}
	if st.published != 3 {
		t.Fatalf("marked %d, want 3", st.published)
	}
	// Nothing new: nothing published again.
	if n, _ := p.publishPending(context.Background()); n != 0 || len(bus.seqs) != 3 {
		t.Fatalf("republished: n=%d seqs=%v", n, bus.seqs)
	}
}

func TestPublisherFailureLeavesChangesUnpublishedAndResumes(t *testing.T) {
	st := newFakeStore()
	svc := New(st, quiet, Options{PollInterval: time.Hour})
	applyN(t, svc, 3)
	bus := &fakeBus{failAt: 2}
	p := NewPublisher(svc, bus, quiet)
	if _, err := p.publishPending(context.Background()); err == nil {
		t.Fatal("want the bus error")
	}
	// Change 1 reached the bus, but nothing was marked, so a retry sends it
	// again with the same message id and the bus drops the repeat.
	if st.published != 0 {
		t.Fatalf("marked %d after a failure", st.published)
	}
	if _, err := p.publishPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st.published != 3 || bus.ids[0] != "1" || bus.ids[1] != "1" {
		t.Fatalf("marked %d, ids %v", st.published, bus.ids)
	}
}

func TestPublisherRunWakesOnWrite(t *testing.T) {
	st := newFakeStore()
	svc := New(st, quiet, Options{PollInterval: time.Hour})
	bus := &fakeBus{sent: make(chan struct{}, 10)}
	p := NewPublisher(svc, bus, quiet)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	applyN(t, svc, 2) // wakes the publisher; the hour-long poll cannot
	<-bus.sent
	<-bus.sent
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
