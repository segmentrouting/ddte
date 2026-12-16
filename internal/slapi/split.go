// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package slapi

import (
	"google.golang.org/protobuf/proto"

	sl "github.com/segmentrouting/dsdn/third_party/cisco-service-layer/gen/go"
)

// split breaks a data message whose encoding exceeds limit bytes into several
// data messages holding consecutive entries, in order. Other messages, and
// data that fits, come back as they are. A single entry larger than limit is
// returned alone, since it cannot be divided.
func split(m *sl.SLBgplsTopoNotifMsg, limit int) []*sl.SLBgplsTopoNotifMsg {
	d := m.GetData()
	if d == nil || len(d.GetEntries()) < 2 || proto.Size(m) <= limit {
		return []*sl.SLBgplsTopoNotifMsg{m}
	}
	half := len(d.Entries) / 2
	mk := func(es []*sl.SLBgplsTopoEntry) *sl.SLBgplsTopoNotifMsg {
		return &sl.SLBgplsTopoNotifMsg{Event: &sl.SLBgplsTopoNotifMsg_Data{Data: &sl.SLBgplsTopoNotif{Entries: es}}}
	}
	return append(split(mk(d.Entries[:half]), limit), split(mk(d.Entries[half:]), limit)...)
}
