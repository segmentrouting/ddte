// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

// Held is an amount held on a link by one reservation, at its hold priority.
type Held struct {
	// Hold is the reservation's hold priority, 0 (strongest) to MaxPriority.
	Hold uint8
	// Bps is the amount held on the link.
	Bps uint64
}

// Available is the bandwidth a reservation with setup priority setup can use on
// a link: the capacity minus everything held at a hold priority at least as
// strong as setup (numerically no larger). Reservations held at a weaker hold
// priority do not count, because a request at setup priority setup may
// preempt them; one at an equal priority is never preempted, so it does count.
// held lists the other reservations on the link, not the requester's own. The
// result is never negative: a link that holds more than its capacity at that
// priority has nothing available.
//
// WatchAvailable reports this per priority, so it is one function.
func Available(capacity uint64, held []Held, setup uint8) uint64 {
	var used uint64
	for _, h := range held {
		if h.Hold <= setup {
			used += h.Bps
		}
	}
	if used >= capacity {
		return 0
	}
	return capacity - used
}

// AvailableByPriority is Available at each setup priority 0 to MaxPriority;
// entry p is what a request with setup priority p can use.
func AvailableByPriority(capacity uint64, held []Held) [MaxPriority + 1]uint64 {
	var out [MaxPriority + 1]uint64
	for p := range out {
		out[p] = Available(capacity, held, uint8(p))
	}
	return out
}

// total is the sum held on a link at every priority.
func total(held []Held) uint64 {
	var n uint64
	for _, h := range held {
		n += h.Bps
	}
	return n
}
