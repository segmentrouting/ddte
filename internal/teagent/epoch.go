// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"crypto/rand"
	"encoding/hex"
	"sync/atomic"
)

// Epoch is the agent's topology epoch: an opaque value that a client compares
// for equality and never orders. Topology sequence numbers mean something only
// inside one epoch, because a new agent, or a new topology feed, numbers its
// topology afresh. The value is random, so one client cannot guess another
// agent's epoch from the first.
type Epoch struct {
	v atomic.Pointer[string]
}

// NewEpoch returns an Epoch holding a new random value.
func NewEpoch() *Epoch {
	e := &Epoch{}
	e.Renew()
	return e
}

// String is the current value.
func (e *Epoch) String() string {
	if p := e.v.Load(); p != nil {
		return *p
	}
	return ""
}

// Renew replaces the value with a new random one and returns it.
func (e *Epoch) Renew() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail on a supported platform; an epoch that
		// could repeat would be worse than stopping.
		panic("teagent: no randomness for an epoch: " + err.Error())
	}
	s := hex.EncodeToString(b[:])
	e.v.Store(&s)
	return s
}
