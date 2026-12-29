// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import (
	"sort"
	"time"
)

// Holding is one reservation's amount on a link, with what is needed to pick
// it as a victim.
type Holding struct {
	// ID identifies the reservation.
	ID int64
	// Hold is its hold priority.
	Hold uint8
	// Bps is the amount it holds on this link.
	Bps uint64
	// Created is when the reservation was made; among equal hold priorities
	// the newest is preempted first. ID breaks a tie.
	Created time.Time
}

// LinkState is what admission needs to know about one link of a request.
type LinkState struct {
	// Key names the link. Links are planned in the order given, which is key
	// order.
	Key string
	// Capacity is the latest reported reservable capacity; nil if no agent has
	// ever reported one, which refuses the request (never zero, never
	// unlimited).
	Capacity *uint64
	// Others holds every other reservation on the link, not the requester's.
	Others []Holding
	// Own is what the requester holds on this link now (0 for a new link).
	Own uint64
	// Want is the amount the requester wants on this link afterwards.
	Want uint64
}

// Why a link refused a request.
const (
	// ReasonNoCapacity: no agent has reported the link's capacity.
	ReasonNoCapacity = "no_capacity"
	// ReasonOversubscribed: the link already holds more than its capacity, so
	// nothing new or larger is admitted on it until it fits again.
	ReasonOversubscribed = "oversubscribed"
	// ReasonCapacity: not enough capacity at the request's priority, even
	// after preempting everything weaker.
	ReasonCapacity = "capacity"
)

// Shortfall is a link that cannot take the request.
type Shortfall struct {
	Key string
	// Want is the amount requested on the link.
	Want uint64
	// Available is what the requester could have used on it at its setup
	// priority (see Available).
	Available uint64
	// Reason is one of the Reason constants.
	Reason string
}

// Plan is the outcome of admission: refused with a shortfall for every link
// that lacks capacity, or admitted, with the reservations to preempt first.
type Plan struct {
	// Shortfalls is empty when the request is admitted.
	Shortfalls []Shortfall
	// Victims lists the reservations to preempt, in the order chosen. Each is
	// released in full, on all its links. Empty unless admitted.
	Victims []int64
}

// Admitted reports whether the request fits.
func (p Plan) Admitted() bool { return len(p.Shortfalls) == 0 }

// PlanAdmission decides a request with setup priority setup over its links. It
// is all or none: the request is admitted only if every link fits once
// weaker reservations are preempted, and it preempts nothing otherwise.
//
// Only a link where the requester wants more than it holds needs admission; a
// link whose amount stays or shrinks is never refused, so shrinking always
// succeeds, even on a link that holds more than its capacity.
//
// On a link that needs admission, a reservation is preemptible if its hold
// priority is numerically larger than setup. Victims are chosen link by link in
// the order given, weakest hold priority first and newest first among equals,
// and a victim chosen for one link counts as gone on the later ones, so the
// plan preempts no more than it needs to.
func PlanAdmission(setup uint8, links []LinkState) Plan {
	var shortfalls []Shortfall
	for _, l := range links {
		if l.Want <= l.Own {
			continue
		}
		if s, short := shortfall(setup, l); short {
			shortfalls = append(shortfalls, s)
		}
	}
	if len(shortfalls) > 0 {
		return Plan{Shortfalls: shortfalls}
	}

	var victims []int64
	gone := map[int64]bool{}
	for _, l := range links {
		if l.Want <= l.Own {
			continue
		}
		var held uint64
		var cands []Holding
		for _, o := range l.Others {
			if gone[o.ID] {
				continue
			}
			held += o.Bps
			if o.Hold > setup {
				cands = append(cands, o)
			}
		}
		// held + Want <= capacity is the goal. Capacity is known: shortfall
		// would have caught a nil one.
		if held+l.Want <= *l.Capacity {
			continue
		}
		need := held + l.Want - *l.Capacity
		sort.Slice(cands, func(i, j int) bool {
			a, b := cands[i], cands[j]
			if a.Hold != b.Hold {
				return a.Hold > b.Hold
			}
			if !a.Created.Equal(b.Created) {
				return a.Created.After(b.Created)
			}
			return a.ID > b.ID
		})
		var freed uint64
		for _, c := range cands {
			if freed >= need {
				break
			}
			gone[c.ID] = true
			victims = append(victims, c.ID)
			freed += c.Bps
		}
	}
	return Plan{Victims: victims}
}

// shortfall reports whether l cannot take its request at setup priority
// setup, and why.
func shortfall(setup uint8, l LinkState) (Shortfall, bool) {
	s := Shortfall{Key: l.Key, Want: l.Want}
	if l.Capacity == nil {
		s.Reason = ReasonNoCapacity
		return s, true
	}
	held := make([]Held, len(l.Others))
	for i, o := range l.Others {
		held[i] = Held{Hold: o.Hold, Bps: o.Bps}
	}
	s.Available = Available(*l.Capacity, held, setup)
	if total(held)+l.Own > *l.Capacity {
		s.Reason = ReasonOversubscribed
		return s, true
	}
	if l.Want > s.Available {
		s.Reason = ReasonCapacity
		return s, true
	}
	return s, false
}

// PlanShedding picks the reservations to preempt on a link whose capacity has
// stayed below what is held on it, so that what remains fits. It takes the
// weakest hold priority first, the newest first among equals (then the higher
// ID), and stops as soon as the rest fits. No reservation is exempt: a real
// cut in reservable bandwidth can take the strongest if it must. It returns
// nothing if the link already fits.
func PlanShedding(capacity uint64, holds []Holding) []int64 {
	var held uint64
	for _, h := range holds {
		held += h.Bps
	}
	if held <= capacity {
		return nil
	}
	order := append([]Holding(nil), holds...)
	sort.Slice(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if a.Hold != b.Hold {
			return a.Hold > b.Hold
		}
		if !a.Created.Equal(b.Created) {
			return a.Created.After(b.Created)
		}
		return a.ID > b.ID
	})
	var victims []int64
	for _, h := range order {
		if held <= capacity {
			break
		}
		victims = append(victims, h.ID)
		held -= h.Bps
	}
	return victims
}
