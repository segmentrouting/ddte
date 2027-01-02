// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"time"

	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	"github.com/segmentrouting/ddte/pkg/graph"
)

// changeTimeout bounds the work one topology change causes, so a stuck identity
// service cannot hold the topology feed.
const changeTimeout = 30 * time.Second

// Reloaded is called after a snapshot replaced the graph: every cached class
// and every recorded basis refers to a graph that is gone, so the cache is
// emptied and every path on a live session is checked.
func (s *Service) Reloaded(uint64) {
	s.state.Load().classes.clear()
	s.process(s.affected(graph.Delta{}, true))
}

// Changed is called after a batch of changes altered the graph. It keeps the
// cached classes the batch cannot have touched, then checks the paths it could
// have, and pushes a PathUpdate for each that is no longer right to the
// session that holds it, and to no other.
//
// A removal can only hurt the paths that depend on the removed element. An
// addition or a change can make any path better, and a prefix change can move
// a destination, so those check every path. Checking is cheap where the
// answer is unchanged: paths of one class share one computation.
func (s *Service) Changed(d graph.Delta) {
	s.state.Load().classes.advance(d)
	s.process(s.affected(d, false))
}

// affected selects the paths on live sessions that a batch could have changed.
// A pending replacement is not checked: the path it replaces is.
func (s *Service) affected(d graph.Delta, all bool) []lease {
	now := s.cfg.Now()
	everything := all || d.Prefixes || len(d.Added) > 0 || len(d.Modified) > 0
	return s.leases.matching(func(l *lease) bool {
		if l.SessionID == "" || l.Pending || !now.Before(l.Expires) {
			return false
		}
		return everything || l.Broad || l.Basis == nil || l.Basis.touches(d.Removed)
	})
}

// process rechecks leases and pushes what changed. One batch runs at a time.
func (s *Service) process(leases []lease) {
	if len(leases) == 0 {
		return
	}
	s.pushMu.Lock()
	defer s.pushMu.Unlock()
	ctx, cancel := context.WithTimeout(s.baseContext(), changeTimeout)
	defer cancel()
	for _, l := range leases {
		s.pushOne(ctx, l)
	}
}

// pushOne rechecks one path and pushes its update.
func (s *Service) pushOne(ctx context.Context, l lease) {
	upd, p, err := s.recheck(ctx, l, l.SessionID)
	if err != nil {
		// The agent could not ask (identity down, cancelled): the path stays as
		// it is, and is checked again on the next retry.
		s.mu.Lock()
		s.retry[l.LeaseID] = struct{}{}
		s.mu.Unlock()
		s.log.Warn("a path could not be rechecked; will retry", "lease", l.LeaseID, "error", err)
		return
	}
	if upd == nil {
		s.leases.refresh(l.PrincipalID, l.LeaseID, p.Basis, p.Broad, p.Sequence)
		// The path is right again, but what the endpoint was last told still
		// stands until it acts on it: forgetting it here would push the same
		// replacement a second time if the topology changed back.
		if !s.leases.outstanding(l.PrincipalID, l.LeaseID) {
			s.leases.setPushed(l.PrincipalID, l.LeaseID, "")
		}
		return
	}
	key := pushKey(upd)
	if l.Pushed == key {
		return
	}
	if sess := s.sessionFor(l.SessionID); sess != nil {
		sess.send(&endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_PathUpdate{PathUpdate: upd}})
		s.leases.setPushed(l.PrincipalID, l.LeaseID, key)
	}
}

func pushKey(u *endpointpb.PathUpdate) string {
	if u.GetKind() == endpointpb.UpdateKind_UPDATE_KIND_REPLACE {
		return "replace:" + u.GetReplacement().GetPathId()
	}
	return "withdraw:" + u.GetReason().String()
}

// recheckAdopted checks, at once, each replacement an endpoint has just adopted
// if the topology has changed since it was computed. A replacement is pending
// until adopted and pending leases are not rechecked, so a change that made it
// wrong (or the old path right again) while it was pending would otherwise wait
// for the next topology change. An adopted replacement whose graph has not
// moved needs no check.
func (s *Service) recheckAdopted(adopted []lease) {
	now := s.g.Sequence()
	var due []lease
	for _, l := range adopted {
		if l.SessionID != "" && now > l.Sequence {
			due = append(due, l)
		}
	}
	s.process(due)
}

// Retry rechecks the paths an earlier check could not complete. Run calls it on
// a timer.
func (s *Service) Retry() {
	s.mu.Lock()
	ids := s.retry
	s.retry = map[string]struct{}{}
	s.mu.Unlock()
	if len(ids) == 0 {
		return
	}
	s.process(s.leases.matching(func(l *lease) bool {
		_, want := ids[l.LeaseID]
		return want && l.SessionID != "" && !l.Pending
	}))
}

func (s *Service) sessionFor(id string) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

// baseContext is the context of Run, so work started by a topology change stops
// with the agent.
func (s *Service) baseContext() context.Context {
	if c, ok := s.base.Load().(context.Context); ok {
		return c
	}
	return context.Background()
}
