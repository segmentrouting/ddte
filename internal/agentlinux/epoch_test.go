// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package agentlinux

import (
	"slices"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
)

// The agent echoes the epoch of each result it installed when it replays, so
// the TE agent can tell a sequence from its own topology from any other.
func TestAReplayEchoesTheEpochOfTheInstalledResult(t *testing.T) {
	cfg := testConfig()
	cfg.Agents = []string{"127.0.0.1:1", "127.0.0.1:2"}
	r := newRig(t, cfg, route("a", dest, "p"))
	res := r.pathResult("path1", "lease1", prefix, carrier)
	res.TopologyVersion.Epoch = "epoch-of-the-first-agent"
	s := r.install("a", res)
	s.close()

	s2 := r.session()
	s2.hello(t)
	ip := s2.recv(t).GetReplay().GetInstalled()[0]
	if ip.GetTopologyEpoch() != "epoch-of-the-first-agent" || ip.GetTopologySequence() != 7 {
		t.Errorf("installed path carries sequence %d and epoch %q", ip.GetTopologySequence(), ip.GetTopologyEpoch())
	}
}

// A TE agent that has no topology yet answers UNAVAILABLE, now with a
// REASON_DRAINING detail. The endpoint agent treats it as it treated UNAVAILABLE
// without one: the session ends, and it tries the next agent in its list.
func TestANotReadyTEAgentIsRetriedOnTheNextAgent(t *testing.T) {
	cfg := testConfig()
	cfg.Agents = []string{"127.0.0.1:1", "127.0.0.1:2"}
	r := newRig(t, cfg, route("a", dest, "p"))
	var calls atomic.Int32
	r.server.refuse = func() error {
		if calls.Add(1) > 1 {
			return nil
		}
		st, err := status.New(codes.Unavailable, "the agent is starting: waiting for topology (feed: service-layer)").
			WithDetails(&commonpb.ErrorDetail{Reason: commonpb.Reason_REASON_DRAINING, Message: "the agent is starting"})
		if err != nil {
			t.Error(err)
		}
		return st.Err()
	}
	r.start()
	s := r.session() // only the second attempt opens a session
	s.hello(t)
	r.dialMu.Lock()
	dials := slices.Clone(r.dials)
	r.dialMu.Unlock()
	if !slices.Equal(dials, []string{"127.0.0.1:1", "127.0.0.1:2"}) {
		t.Errorf("dialled %v, want the second agent tried after the first said it was starting", dials)
	}
}
