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
	const age = 7 * 24 * time.Hour
	lim := StreamLimits{MaxAge: age, MaxBytes: DefaultStreamMaxBytes}
	const capped = 1 << 20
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
		{"limits, short age is raised", jetstream.StreamConfig{Name: "goBMP", Retention: jetstream.LimitsPolicy, MaxAge: time.Hour, MaxBytes: capped}, 9, actionRaiseLimits, nil},
		{"limits, enough age and a size cap are kept", jetstream.StreamConfig{Name: "goBMP", Retention: jetstream.LimitsPolicy, MaxAge: 30 * 24 * time.Hour, MaxBytes: capped}, 9, actionNone, nil},
		{"limits, no age limit but a size cap is kept", jetstream.StreamConfig{Name: "goBMP", Retention: jetstream.LimitsPolicy, MaxBytes: capped}, 9, actionNone, nil},
		{"limits, exactly the age is kept", jetstream.StreamConfig{Name: "goBMP", Retention: jetstream.LimitsPolicy, MaxAge: age, MaxBytes: capped}, 9, actionNone, nil},
		{"limits, unlimited size (-1) gets the cap", jetstream.StreamConfig{Name: "goBMP", Retention: jetstream.LimitsPolicy, MaxAge: age, MaxBytes: -1}, 9, actionRaiseLimits, nil},
		{"limits, size never set (0) gets the cap", jetstream.StreamConfig{Name: "goBMP", Retention: jetstream.LimitsPolicy, MaxAge: age}, 9, actionRaiseLimits, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := planStream(tc.cfg, tc.msgs, lim)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if got != tc.action {
				t.Fatalf("action = %d, want %d", got, tc.action)
			}
		})
	}
}
