// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
)

func lb(key string, bps uint64) *registrypb.LinkBandwidth {
	return &registrypb.LinkBandwidth{LinkKey: key, BandwidthBps: bps}
}

// wantCode checks the gRPC code and the ErrorDetail reason of an error.
func wantCode(t *testing.T, err error, code codes.Code, reason commonpb.Reason) {
	t.Helper()
	st, ok := status.FromError(err)
	if !ok || st.Code() != code {
		t.Fatalf("error %v, want code %v", err, code)
	}
	for _, d := range st.Details() {
		if ed, ok := d.(*commonpb.ErrorDetail); ok && ed.GetReason() == reason {
			return
		}
	}
	t.Errorf("error %v carries no ErrorDetail with reason %v", err, reason)
}

func TestValidateLinks(t *testing.T) {
	tooMany := make([]*registrypb.LinkBandwidth, MaxLinksPerRequest+1)
	for i := range tooMany {
		tooMany[i] = lb(fmt.Sprintf("l%d", i), 1)
	}
	over := MaxBandwidthBps + 1
	for _, tc := range []struct {
		name  string
		links []*registrypb.LinkBandwidth
		want  string // "" for valid
	}{
		{"one link", []*registrypb.LinkBandwidth{lb("a", 1)}, ""},
		{"largest amount", []*registrypb.LinkBandwidth{lb("a", MaxBandwidthBps)}, ""},
		{"the most links", tooMany[:MaxLinksPerRequest], ""},
		{"longest key", []*registrypb.LinkBandwidth{lb(strings.Repeat("k", MaxLinkKeyBytes), 1)}, ""},
		{"none", nil, "no links"},
		{"too many links", tooMany, "most allowed"},
		{"empty key", []*registrypb.LinkBandwidth{lb("", 1)}, "empty"},
		{"key too long", []*registrypb.LinkBandwidth{lb(strings.Repeat("k", MaxLinkKeyBytes+1), 1)}, "longer"},
		{"key not text", []*registrypb.LinkBandwidth{lb("a\xffb", 1)}, "valid text"},
		{"key with NUL", []*registrypb.LinkBandwidth{lb("a\x00b", 1)}, "valid text"},
		{"zero amount", []*registrypb.LinkBandwidth{lb("a", 0)}, "bandwidth_bps"},
		{"amount too large", []*registrypb.LinkBandwidth{lb("a", MaxBandwidthBps+1)}, "bandwidth_bps"},
		{"duplicate link", []*registrypb.LinkBandwidth{lb("a", 1), lb("a", 2)}, "twice"},
		{"capacity too large", []*registrypb.LinkBandwidth{{LinkKey: "a", BandwidthBps: 1, LinkCapacityBps: &over}}, "link_capacity_bps"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validateLinks(tc.links)
			if tc.want == "" {
				if err != nil || len(got) != len(tc.links) {
					t.Fatalf("got %d links, %v", len(got), err)
				}
				return
			}
			wantCode(t, err, codes.InvalidArgument, commonpb.Reason_REASON_INVALID_REQUEST)
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func TestValidateLinksSortsAndKeepsCapacity(t *testing.T) {
	c := uint64(100)
	got, err := validateLinks([]*registrypb.LinkBandwidth{lb("b", 2), {LinkKey: "a", BandwidthBps: 1, LinkCapacityBps: &c}})
	if err != nil || got[0].Key != "a" || got[1].Key != "b" || got[0].Capacity == nil || *got[0].Capacity != 100 || got[1].Capacity != nil {
		t.Errorf("got %+v, %v", got, err)
	}
	// A reported capacity of zero is a report, not an unknown.
	z := uint64(0)
	got, err = validateLinks([]*registrypb.LinkBandwidth{{LinkKey: "a", BandwidthBps: 1, LinkCapacityBps: &z}})
	if err != nil || got[0].Capacity == nil || *got[0].Capacity != 0 {
		t.Errorf("zero capacity: %+v, %v", got, err)
	}
}

func TestValidatePriorities(t *testing.T) {
	for _, tc := range []struct {
		setup, hold uint32
		ok          bool
	}{
		{0, 0, true}, {7, 7, true}, {3, 3, true}, {5, 2, true}, {7, 0, true},
		{2, 5, false}, {0, 1, false}, {8, 0, false}, {7, 8, false}, {8, 8, false}, {1 << 31, 0, false},
	} {
		err := validatePriorities(tc.setup, tc.hold)
		if (err == nil) != tc.ok {
			t.Errorf("setup %d hold %d: %v, want ok=%v", tc.setup, tc.hold, err, tc.ok)
		}
		if err != nil {
			wantCode(t, err, codes.InvalidArgument, commonpb.Reason_REASON_INVALID_REQUEST)
		}
	}
}

func TestValidateTimes(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	ts := func(d time.Duration) *timestamppb.Timestamp { return timestamppb.New(now.Add(d)) }

	if end, err := validateTimes(nil, nil, now); err != nil || end != nil {
		t.Errorf("no times: %v, %v", end, err)
	}
	end, err := validateTimes(nil, ts(time.Second), now)
	if err != nil || end == nil || !end.Equal(now.Add(time.Second)) {
		t.Errorf("end one second out: %v, %v", end, err)
	}
	for name, e := range map[string]*timestamppb.Timestamp{
		"end now": ts(0), "end in the past": ts(-time.Hour),
		"end not a time": {Seconds: 1 << 60},
	} {
		_, err := validateTimes(nil, e, now)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		wantCode(t, err, codes.InvalidArgument, commonpb.Reason_REASON_INVALID_REQUEST)
	}
	// Any start_time is unimplemented, however sensible.
	for name, s := range map[string]*timestamppb.Timestamp{"future": ts(time.Hour), "past": ts(-time.Hour), "now": ts(0)} {
		_, err := validateTimes(s, ts(2*time.Hour), now)
		if err == nil {
			t.Errorf("start %s accepted", name)
			continue
		}
		wantCode(t, err, codes.Unimplemented, commonpb.Reason_REASON_UNIMPLEMENTED)
	}
}

func TestAgentName(t *testing.T) {
	ctx := func(v ...string) context.Context {
		return metadata.NewIncomingContext(context.Background(), metadata.MD{AgentMetadata: v})
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want string
	}{
		{"none", context.Background(), devAgent},
		{"named", ctx("te-agent-1"), "te-agent-1"},
		{"trimmed", ctx("  te-agent-1 "), "te-agent-1"},
		{"empty", ctx(""), devAgent},
		{"too long", ctx(strings.Repeat("a", MaxAgentNameBytes+1)), devAgent},
		{"longest", ctx(strings.Repeat("a", MaxAgentNameBytes)), strings.Repeat("a", MaxAgentNameBytes)},
		{"control character", ctx("a\nb"), devAgent},
		{"not ASCII", ctx("agênt"), devAgent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentName(tc.ctx); got != tc.want {
				t.Errorf("agentName = %q, want %q", got, tc.want)
			}
		})
	}
}
