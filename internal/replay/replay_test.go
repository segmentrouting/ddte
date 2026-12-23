// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package replay

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/segmentrouting/ddte/internal/dataset"
)

const datasetDir = "../../lab/datasets/srv6-labs-22/gobmp"

// datasetMessages is the number of messages in the dataset, the sum of the
// manifest's topic counts.
const datasetMessages = 1982

type published struct {
	subject string
	data    []byte
	at      time.Time // fake clock reading when published
}

// fakeBus records publishes, and drives the fake clock so no test sleeps.
type fakeBus struct {
	clock *fakeClock
	got   []published
	// onPublish, if set, runs after each publish.
	onPublish func(n int)
	failAfter int // fail the publish after this many; 0 never
}

func (b *fakeBus) Publish(_ context.Context, subject string, data []byte) error {
	if b.failAfter > 0 && len(b.got) >= b.failAfter {
		return errors.New("bus refused")
	}
	b.got = append(b.got, published{subject, append([]byte(nil), data...), b.clock.now})
	if b.onPublish != nil {
		b.onPublish(len(b.got))
	}
	return nil
}

// fakeClock advances only when asked to sleep.
type fakeClock struct {
	now    time.Time
	sleeps []time.Duration
}

func (c *fakeClock) Now() time.Time { return c.now }
func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.sleeps = append(c.sleeps, d)
	c.now = c.now.Add(d)
	return nil
}

func newFakes() (*fakeBus, *fakeClock) {
	c := &fakeClock{now: time.Date(2030, 1, 2, 3, 4, 5, 6, time.UTC)}
	return &fakeBus{clock: c}, c
}

func run(t *testing.T, bus *fakeBus, c *fakeClock, o Options) error {
	t.Helper()
	o.Dir = datasetDir
	return New(bus, c, o).Run(context.Background())
}

func TestPublishesEveryMessageOnItsSubjectInOrder(t *testing.T) {
	bus, clock := newFakes()
	if err := run(t, bus, clock, Options{Loops: 1}); err != nil {
		t.Fatal(err)
	}
	var want []published
	for _, tp := range dataset.Topics() {
		err := dataset.EachMessage(filepath.Join(datasetDir, dataset.FileName(tp.Name)), func(l []byte) error {
			want = append(want, published{subject: "gobmp.parsed." + tp.Name, data: append([]byte(nil), l...)})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(bus.got) != len(want) || len(want) != datasetMessages {
		t.Fatalf("published %d messages, want %d (%d in the dataset)", len(bus.got), len(want), datasetMessages)
	}
	for i := range want {
		if bus.got[i].subject != want[i].subject || string(bus.got[i].data) != string(want[i].data) {
			t.Fatalf("message %d differs: got %s, want %s", i, bus.got[i].subject, want[i].subject)
		}
	}
	if len(clock.sleeps) != 0 {
		t.Errorf("rate 0 slept %d times", len(clock.sleeps))
	}
}

func TestRestampChangesOnlyTheTimestamp(t *testing.T) {
	bus, clock := newFakes()
	if err := run(t, bus, clock, Options{Loops: 1, Restamp: true, Rate: 1000}); err != nil {
		t.Fatal(err)
	}
	plain, pclock := newFakes()
	if err := run(t, plain, pclock, Options{Loops: 1}); err != nil {
		t.Fatal(err)
	}
	for i, m := range bus.got {
		var got, orig map[string]json.RawMessage
		if err := json.Unmarshal(m.data, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(plain.got[i].data, &orig); err != nil {
			t.Fatal(err)
		}
		var ts string
		if err := json.Unmarshal(got["timestamp"], &ts); err != nil {
			t.Fatal(err)
		}
		// The stamp is the clock's reading when the message was published,
		// which is one pacing sleep earlier than the publish itself.
		if parsed, err := time.Parse(time.RFC3339Nano, ts); err != nil || parsed.After(m.at) || m.at.Sub(parsed) > time.Millisecond {
			t.Fatalf("message %d: timestamp %q, published at %v", i, ts, m.at)
		}
		delete(got, "timestamp")
		delete(orig, "timestamp")
		if len(got) != len(orig) {
			t.Fatalf("message %d: field count changed", i)
		}
		for k, v := range orig {
			if string(got[k]) != string(v) {
				t.Fatalf("message %d: field %q changed", i, k)
			}
		}
	}
}

func TestRatePacesEveryMessage(t *testing.T) {
	bus, clock := newFakes()
	if err := run(t, bus, clock, Options{Loops: 1, Rate: 200}); err != nil {
		t.Fatal(err)
	}
	if len(clock.sleeps) != len(bus.got) {
		t.Fatalf("%d sleeps for %d messages", len(clock.sleeps), len(bus.got))
	}
	for _, d := range clock.sleeps {
		if d != 5*time.Millisecond {
			t.Fatalf("sleep %v, want 5ms for 200 msg/s", d)
		}
	}
}

func TestLoops(t *testing.T) {
	bus, clock := newFakes()
	if err := run(t, bus, clock, Options{Loops: 3}); err != nil {
		t.Fatal(err)
	}
	if len(bus.got) != 3*datasetMessages {
		t.Fatalf("published %d, want %d", len(bus.got), 3*datasetMessages)
	}
}

func TestLoopForeverStopsWhenContextEnds(t *testing.T) {
	bus, clock := newFakes()
	ctx, cancel := context.WithCancel(context.Background())
	bus.onPublish = func(n int) {
		if n == 2000 { // past the first pass
			cancel()
		}
	}
	err := New(bus, clock, Options{Dir: datasetDir, Loops: 0, Rate: 1000}).Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if len(bus.got) != 2000 {
		t.Fatalf("published %d after cancel, want 2000", len(bus.got))
	}
}

func TestBusErrorStopsTheReplayAndIsReported(t *testing.T) {
	bus, clock := newFakes()
	bus.failAfter = 10
	err := run(t, bus, clock, Options{Loops: 1})
	if err == nil || len(bus.got) != 10 {
		t.Fatalf("err=%v after %d messages, want failure after 10", err, len(bus.got))
	}
}

func TestMissingDatasetFileIsAnError(t *testing.T) {
	bus, clock := newFakes()
	if err := New(bus, clock, Options{Dir: t.TempDir(), Loops: 1}).Run(context.Background()); err == nil {
		t.Fatal("expected an error for an empty dataset directory")
	}
}

func TestNegativeRateIsRejected(t *testing.T) {
	bus, clock := newFakes()
	if err := run(t, bus, clock, Options{Loops: 1, Rate: -1}); err == nil {
		t.Fatal("expected an error")
	}
}

// A generated dataset replays like a recorded one: every topic file exists,
// including the empty ones.
func TestGeneratedDatasetReplays(t *testing.T) {
	bus, clock := newFakes()
	o := Options{Dir: "../../lab/datasets/srv6-labs-7-node/gobmp", Loops: 1}
	if err := New(bus, clock, o).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(bus.got) != 135 {
		t.Fatalf("published %d messages, want 135", len(bus.got))
	}
}
