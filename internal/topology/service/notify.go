// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

// Package service serves the topology to apps: the TopologyService gRPC API,
// the in-process wake-up that lets a change stream block instead of poll, and
// retention of the change log.
package service

import "sync"

// Notifier wakes everyone waiting for the next write. A waiter takes Wait()
// before it reads, so a write that lands between its read and its wait is not
// missed: the channel it holds is closed by that write.
type Notifier struct {
	mu sync.Mutex
	ch chan struct{}
}

// NewNotifier returns a Notifier.
func NewNotifier() *Notifier { return &Notifier{ch: make(chan struct{})} }

// Wait returns a channel that is closed by the next Notify.
func (n *Notifier) Wait() <-chan struct{} {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.ch
}

// Notify wakes all current waiters.
func (n *Notifier) Notify() {
	n.mu.Lock()
	defer n.mu.Unlock()
	close(n.ch)
	n.ch = make(chan struct{})
}
