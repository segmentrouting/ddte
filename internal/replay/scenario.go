// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package replay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/segmentrouting/ddte/internal/dataset"
)

// Scenario is a timed list of events played after the dataset is loaded. The
// export holds only "add" messages, so a link going down has to be made: the
// event republishes the recorded message with its action changed to "del",
// and for a link without its link IDs, as GoBMP's withdrawal has none.
//
// File format (YAML):
//
//	events:
//	  - at: 10s            # offset from the end of the initial load
//	    topic: ls_link
//	    action: del        # "add" or "del"
//	    match:             # every pair must equal the message's top-level field
//	      local_link_ip: 2001:db8:9:9::1
//	      remote_link_ip: 2001:db8:9:9::2
type Scenario struct {
	Events []Event `yaml:"events"`
}

// Event republishes the dataset messages that match, with a changed action.
type Event struct {
	At     Duration       `yaml:"at"`
	Topic  string         `yaml:"topic"`
	Action string         `yaml:"action"`
	Match  map[string]any `yaml:"match"`
}

// Duration is a time.Duration that reads as "10s" in YAML.
type Duration time.Duration

// UnmarshalYAML parses a Go duration string.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	*d = Duration(v)
	return nil
}

// LoadScenario reads and validates a scenario file.
func LoadScenario(path string) (*Scenario, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var s Scenario
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := s.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &s, nil
}

// Validate checks every event, so a mistake fails at start-up and not halfway
// through a replay.
func (s *Scenario) Validate() error {
	known := map[string]bool{}
	for _, t := range dataset.Topics() {
		known[t.Name] = true
	}
	for i, e := range s.Events {
		switch {
		case e.At < 0:
			return fmt.Errorf("event %d: at is negative", i)
		case !known[e.Topic]:
			return fmt.Errorf("event %d: unknown topic %q", i, e.Topic)
		case e.Action != "add" && e.Action != "del":
			return fmt.Errorf("event %d: action %q is not add or del", i, e.Action)
		case len(e.Match) == 0:
			return fmt.Errorf("event %d: match is empty, which would select every message", i)
		}
	}
	return nil
}

// playScenario waits for each event's offset, in time order, then publishes
// the messages it selects. Events with the same offset keep file order.
func (r *Replayer) playScenario(ctx context.Context) error {
	events := append([]Event(nil), r.opts.Scenario.Events...)
	sort.SliceStable(events, func(i, j int) bool { return events[i].At < events[j].At })
	var elapsed time.Duration
	for i, e := range events {
		if wait := time.Duration(e.At) - elapsed; wait > 0 {
			if err := r.clock.Sleep(ctx, wait); err != nil {
				return err
			}
			elapsed = time.Duration(e.At)
		}
		n, err := r.playEvent(ctx, e)
		if err != nil {
			return fmt.Errorf("scenario event %d: %w", i, err)
		}
		if n == 0 {
			return fmt.Errorf("scenario event %d: no %s message matches %v", i, e.Topic, e.Match)
		}
	}
	return nil
}

// playEvent publishes every matching message and returns how many it sent.
func (r *Replayer) playEvent(ctx context.Context, e Event) (int, error) {
	n := 0
	path := filepath.Join(r.opts.Dir, dataset.FileName(e.Topic))
	err := dataset.EachMessage(path, func(line []byte) error {
		ok, err := matches(line, e.Match)
		if err != nil || !ok {
			return err
		}
		var msg []byte
		if e.Action == "del" {
			msg, err = dataset.Withdrawal(e.Topic, line)
		} else {
			msg, err = dataset.SetStringField(line, "action", e.Action)
		}
		if err != nil {
			return err
		}
		n++
		return r.publish(ctx, e.Topic, msg)
	})
	return n, err
}

// matches reports whether every pair in want equals the message's top-level
// field. Values compare as decoded JSON, so 100000 matches 100000 whatever
// its YAML spelling; nested fields are not matched.
func matches(msg []byte, want map[string]any) (bool, error) {
	var have map[string]json.RawMessage
	if err := json.Unmarshal(msg, &have); err != nil {
		return false, err
	}
	for k, w := range want {
		raw, ok := have[k]
		if !ok {
			return false, nil
		}
		var got any
		if err := json.Unmarshal(raw, &got); err != nil {
			return false, err
		}
		if fmt.Sprint(got) != fmt.Sprint(w) {
			return false, nil
		}
	}
	return true, nil
}
