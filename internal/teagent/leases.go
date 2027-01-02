// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"strings"
	"sync"
	"time"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
)

// lease is one installed path and the lease that keeps it. It carries what is
// needed to recompute the path without the original request.
type lease struct {
	LeaseID, PathID string
	// PrincipalID owns the lease; no other principal can renew or release it.
	PrincipalID string
	// SessionID is the stream the path was issued on; empty for a unary
	// request, or for a session that has dropped.
	SessionID string
	// Detached is when the session dropped; zero while attached.
	Detached time.Time
	Expires  time.Time

	// Replacement is the path ID a recheck issued to replace this path, so a
	// second recheck before the endpoint switches does not issue another.
	Replacement string

	Spec  pathSpec
	Instr []*commonpb.Instruction
	// Sequence is the topology sequence the instructions were computed at.
	Sequence uint64
	// Basis is what the path depends on, so a topology change that touches none
	// of it need not recompute the path; Broad means it depends on everything.
	Basis basis
	Broad bool
	// Pending is a replacement the agent issued that the endpoint has not yet
	// adopted. It becomes live when the endpoint renews it, and until then the
	// path it replaces is the one that is checked.
	Pending bool
	// Pushed is the last update pushed for this path ("replace:<new path ID>"
	// or "withdraw:<reason>"), so the same update is not pushed twice. It is
	// kept while a replacement it names is still pending and after a
	// withdrawal, whatever the topology does in between, and cleared when a
	// recheck finds the path right and nothing is outstanding (see
	// outstanding).
	Pushed string
}

// leaseTable holds leases by lease ID and by path ID. All methods are safe for
// concurrent use.
type leaseTable struct {
	mu     sync.Mutex
	byID   map[string]*lease
	byPath map[string]string
	count  map[string]int // by principal
}

func newLeaseTable() *leaseTable {
	return &leaseTable{byID: map[string]*lease{}, byPath: map[string]string{}, count: map[string]int{}}
}

// add stores a lease. It reports false if the principal is at its quota or an
// ID is already taken.
func (t *leaseTable) add(l lease, quota int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, taken := t.byID[l.LeaseID]; taken {
		return false
	}
	if _, taken := t.byPath[l.PathID]; taken {
		return false
	}
	if t.count[l.PrincipalID] >= quota {
		return false
	}
	t.insert(&l)
	return true
}

func (t *leaseTable) insert(l *lease) {
	t.byID[l.LeaseID] = l
	t.byPath[l.PathID] = l.LeaseID
	t.count[l.PrincipalID]++
}

func (t *leaseTable) remove(l *lease) {
	delete(t.byID, l.LeaseID)
	delete(t.byPath, l.PathID)
	if t.count[l.PrincipalID]--; t.count[l.PrincipalID] <= 0 {
		delete(t.count, l.PrincipalID)
	}
}

// reattach restores a lease a Replay names. If the lease is unknown it is
// created from l; if it exists for the same principal and path it moves to the
// new session. It reports false if the ID belongs to someone else, names
// another path, or the principal is over quota.
func (t *leaseTable) reattach(l lease, quota int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if old, ok := t.byID[l.LeaseID]; ok {
		if old.PrincipalID != l.PrincipalID || old.PathID != l.PathID {
			return false
		}
		old.SessionID, old.Detached, old.Expires = l.SessionID, time.Time{}, l.Expires
		old.Spec, old.Instr, old.Sequence = l.Spec, l.Instr, l.Sequence
		return true
	}
	if _, taken := t.byPath[l.PathID]; taken || t.count[l.PrincipalID] >= quota {
		return false
	}
	t.insert(&l)
	return true
}

// get returns a copy of a lease owned by principal. A lease past its expiry is
// still returned; the caller decides what that means.
func (t *leaseTable) get(principal, leaseID string) (lease, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	l, ok := t.byID[leaseID]
	if !ok || l.PrincipalID != principal {
		return lease{}, false
	}
	return *l, true
}

// byPathID returns a copy of the lease of a path owned by principal.
func (t *leaseTable) byPathID(principal, pathID string) (lease, bool) {
	t.mu.Lock()
	id, ok := t.byPath[pathID]
	t.mu.Unlock()
	if !ok {
		return lease{}, false
	}
	return t.get(principal, id)
}

// renew extends a live lease and returns it. An unknown, foreign or expired
// lease is reported false; an expired one is removed.
func (t *leaseTable) renew(principal, leaseID string, now time.Time, d time.Duration) (lease, bool) {
	l, _, ok := t.renewAdopting(principal, leaseID, now, d)
	return l, ok
}

// renewAdopting is renew, and also reports whether the lease was a pending
// replacement this renewal made live: the endpoint has adopted it.
func (t *leaseTable) renewAdopting(principal, leaseID string, now time.Time, d time.Duration) (l lease, adopted, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p, found := t.byID[leaseID]
	if !found || p.PrincipalID != principal {
		return lease{}, false, false
	}
	if !now.Before(p.Expires) {
		t.remove(p)
		return lease{}, false, false
	}
	adopted = p.Pending
	p.Expires = now.Add(d)
	p.Pending = false
	return *p, adopted, true
}

// outstanding reports whether the last update pushed for a lease is still
// something the endpoint has not acted on, so that pushing it again would tell
// it nothing: a replacement the endpoint has not adopted (it is still pending)
// or a withdrawal. It is false once the replacement was adopted or dropped (by
// a newer one, or because it expired), and for a lease that is gone.
func (t *leaseTable) outstanding(principal, leaseID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	l, ok := t.byID[leaseID]
	if !ok || l.PrincipalID != principal {
		return false
	}
	if strings.HasPrefix(l.Pushed, "withdraw:") {
		return true
	}
	if l.Replacement == "" || l.Pushed != "replace:"+l.Replacement {
		return false
	}
	r, ok := t.byID[t.byPath[l.Replacement]]
	return ok && r.Pending
}

// release removes the leases principal owns among ids.
func (t *leaseTable) release(principal string, ids []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, id := range ids {
		if l, ok := t.byID[id]; ok && l.PrincipalID == principal {
			t.remove(l)
		}
	}
}

// detach marks a dropped session's leases, so they survive for a reconnect.
func (t *leaseTable) detach(sessionID string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, l := range t.byID {
		if l.SessionID == sessionID {
			l.SessionID, l.Detached = "", now
		}
	}
}

// sweep removes expired leases and leases detached for longer than stale. It
// returns how many it removed.
func (t *leaseTable) sweep(now time.Time, stale time.Duration) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, l := range t.byID {
		if !now.Before(l.Expires) || (!l.Detached.IsZero() && now.Sub(l.Detached) >= stale) {
			t.remove(l)
			n++
		}
	}
	return n
}

// size is the number of leases held.
func (t *leaseTable) size() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.byID)
}

// setReplacement records the path that replaces a lease's path.
func (t *leaseTable) setReplacement(principal, leaseID, pathID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if l, ok := t.byID[leaseID]; ok && l.PrincipalID == principal {
		l.Replacement = pathID
	}
}

// refresh records what a recheck found for a lease whose path is unchanged: a
// topology change can add an equal-cost branch without changing the encoding,
// and the basis must follow it.
func (t *leaseTable) refresh(principal, leaseID string, b basis, broad bool, seq uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if l, ok := t.byID[leaseID]; ok && l.PrincipalID == principal {
		l.Basis, l.Broad, l.Sequence = b, broad, seq
	}
}

// setPushed records the last update pushed for a lease.
func (t *leaseTable) setPushed(principal, leaseID, what string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if l, ok := t.byID[leaseID]; ok && l.PrincipalID == principal {
		l.Pushed = what
	}
}

// dropPending removes the replacement path pathID if it is still pending, so a
// replacement the endpoint never saw does not outlive the one that supersedes it.
func (t *leaseTable) dropPending(principal, pathID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if id, ok := t.byPath[pathID]; ok {
		if l := t.byID[id]; l != nil && l.PrincipalID == principal && l.Pending {
			t.remove(l)
		}
	}
}

// matching returns copies of the leases keep selects.
func (t *leaseTable) matching(keep func(*lease) bool) []lease {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []lease
	for _, l := range t.byID {
		if keep(l) {
			out = append(out, *l)
		}
	}
	return out
}
