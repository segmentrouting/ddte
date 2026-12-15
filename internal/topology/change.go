// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package topology

import (
	"time"

	topologypb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/topology/v1alpha1"
)

// Message is one raw message from a topology source, before normalization.
type Message struct {
	// Topic names the kind of message in the source's own vocabulary; for
	// GoBMP it is the topic without its prefix, such as "ls_link".
	Topic string
	// Payload is the message body as the source published it.
	Payload []byte
}

// Change is one normalized change to the topology: an element created or
// updated, or an element removed. The store assigns sequence numbers; an
// adapter never does.
type Change struct {
	Op         topologypb.ChangeOp
	Element    *topologypb.Element
	ObservedAt time.Time
	// Source names the adapter that produced the change, for example "gobmp".
	Source string
}

// Adapter turns one source's raw messages into normalized topology changes.
// GoBMP is the first adapter; others (gNMI through gnmic, an XR Service Layer
// feed) produce the same elements with the same keys, so the rest of the
// platform never learns which source a change came from.
//
// An adapter is stateful: one message can change several elements (a router's
// second IS-IS level, a link whose remote node has just arrived), and it
// returns only the elements whose normalized form actually changed, so feeding
// it the same messages twice yields no changes the second time. It is not safe
// for concurrent use.
type Adapter interface {
	// Apply processes one message and returns the changes it caused.
	Apply(Message) ([]Change, error)
	// ApplyBatch processes messages as one unit and returns only the net
	// change: an element created and removed within the batch, or changed
	// several times, shows up once or not at all. A consumer catching up
	// after a restart uses it, so it never publishes states that existed
	// only part-way through a replay. If a message is rejected, the messages
	// before it stay applied and their net change is returned with the error.
	ApplyBatch([]Message) ([]Change, error)
	// Begin and End bracket a batch too large to hold in memory: messages
	// applied between them with Apply have their changes discarded, and End
	// returns the net change since Begin.
	Begin()
	End() []Change
	// Elements returns the current normalized state, ordered by element
	// kind then key.
	Elements() []*topologypb.Element
}
