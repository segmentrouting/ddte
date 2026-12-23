// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package ingest

import (
	"errors"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

func TestPlanStream(t *testing.T) {
	const want = 7 * 24 * time.Hour
	cases := []struct {
		name    string
		cfg     jetstream.StreamConfig
		msgs    uint64
		action  streamAction
		wantErr error
	}{
		{"GoBMP's own stream, empty: created again", jetstream.StreamConfig{Name: "goBMP", Retention: jetstream.InterestPolicy, MaxAge: 15 * time.Minute}, 0, actionRecreate, nil},
		{"GoBMP's own stream with messages: refused", jetstream.StreamConfig{Name: "goBMP", Retention: jetstream.InterestPolicy, MaxAge: 15 * time.Minute}, 4, actionNone, ErrWrongRetention},
		{"work queue retention with messages: refused", jetstream.StreamConfig{Name: "goBMP", Retention: jetstream.WorkQueuePolicy}, 1, actionNone, ErrWrongRetention},
		{"limits, short age is raised", jetstream.StreamConfig{Name: "goBMP", Retention: jetstream.LimitsPolicy, MaxAge: time.Hour}, 9, actionRaiseMaxAge, nil},
		{"limits, enough age is kept", jetstream.StreamConfig{Name: "goBMP", Retention: jetstream.LimitsPolicy, MaxAge: 30 * 24 * time.Hour}, 9, actionNone, nil},
		{"limits, no age limit is kept", jetstream.StreamConfig{Name: "goBMP", Retention: jetstream.LimitsPolicy}, 9, actionNone, nil},
		{"limits, exactly the age is kept", jetstream.StreamConfig{Name: "goBMP", Retention: jetstream.LimitsPolicy, MaxAge: want}, 9, actionNone, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := planStream(tc.cfg, tc.msgs, want)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if got != tc.action {
				t.Fatalf("action = %d, want %d", got, tc.action)
			}
		})
	}
}
