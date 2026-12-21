// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package slapi

import (
	"time"

	sl "github.com/segmentrouting/ddte/third_party/cisco-service-layer/gen/go"
)

// Kind says what a Record holds.
type Kind string

// The kinds of record. Only Start, Data and End are published to NATS; the
// others appear in the capture so it shows the whole story of a session.
const (
	// KindConnect: a subscription was opened.
	KindConnect Kind = "connect"
	// KindStatus: the router acknowledged the request (SL_SUCCESS).
	KindStatus Kind = "status"
	// KindStart: the router starts a full set of data; whatever was received
	// before is stale until it is sent again.
	KindStart Kind = "start"
	// KindData: entries to add, update or delete.
	KindData Kind = "data"
	// KindEnd: the full set is complete; anything not re-sent is stale.
	KindEnd Kind = "end"
	// KindError: the router reported an error status for the request.
	KindError Kind = "error"
	// KindDisconnect: the subscription ended; Err says why.
	KindDisconnect Kind = "disconnect"
)

// Published reports whether records of this kind go to NATS.
func (k Kind) Published() bool { return k == KindStart || k == KindData || k == KindEnd }

// Record is one event in a router's subscription.
type Record struct {
	Time   time.Time
	Router string
	// Session counts this router's subscriptions from 1. A new session means
	// the subscription restarted, so a consumer can tell it from a continuation.
	Session uint64
	// Seq is the record's position within the session, from 1.
	Seq  uint64
	Kind Kind
	// Msg is the router's message, unchanged; nil for connect and disconnect.
	Msg *sl.SLBgplsTopoNotifMsg
	// Err is the reason for a disconnect or the router's error status.
	Err string
}
