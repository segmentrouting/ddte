// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package slapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	sl "github.com/segmentrouting/dsdn/third_party/cisco-service-layer/gen/go"
)

// line is one capture record. The message is protobuf JSON so the capture is
// readable and loads back into the same message.
type line struct {
	Time    time.Time       `json:"time"`
	Router  string          `json:"router"`
	Session uint64          `json:"session"`
	Seq     uint64          `json:"seq"`
	Kind    Kind            `json:"kind"`
	Error   string          `json:"error,omitempty"`
	Message json.RawMessage `json:"message,omitempty"`
}

// CaptureSink writes every record, of every kind, as one JSON line.
type CaptureSink struct {
	mu sync.Mutex
	w  io.Writer
}

// NewCaptureSink writes to w, which the caller closes.
func NewCaptureSink(w io.Writer) *CaptureSink { return &CaptureSink{w: w} }

// Emit appends r. A write failure is fatal: a capture with holes is worse than
// no capture.
func (c *CaptureSink) Emit(_ context.Context, r Record) error {
	l := line{Time: r.Time, Router: r.Router, Session: r.Session, Seq: r.Seq, Kind: r.Kind, Error: r.Err}
	if r.Msg != nil {
		b, err := protojson.Marshal(r.Msg)
		if err != nil {
			return Fatal(fmt.Errorf("encoding message: %w", err))
		}
		l.Message = b
	}
	b, err := json.Marshal(l)
	if err != nil {
		return Fatal(err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.w.Write(append(b, '\n')); err != nil {
		return Fatal(fmt.Errorf("writing capture: %w", err))
	}
	return nil
}

// ReadCapture reads records back from a capture, in file order.
func ReadCapture(r io.Reader) ([]Record, error) {
	var out []Record
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for n := 1; sc.Scan(); n++ {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var l line
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return nil, fmt.Errorf("capture line %d: %w", n, err)
		}
		rec := Record{Time: l.Time, Router: l.Router, Session: l.Session, Seq: l.Seq, Kind: l.Kind, Err: l.Error}
		if len(l.Message) > 0 {
			rec.Msg = &sl.SLBgplsTopoNotifMsg{}
			if err := protojson.Unmarshal(l.Message, rec.Msg); err != nil {
				return nil, fmt.Errorf("capture line %d: %w", n, err)
			}
		}
		out = append(out, rec)
	}
	return out, sc.Err()
}
