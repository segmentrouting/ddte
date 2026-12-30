// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package replay

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/segmentrouting/ddte/internal/dataset"
)

// An IS-IS link in srv6-labs-22, in both MT0 and MT2 copies of one direction.
var linkMatch = map[string]any{"local_link_ip": "10.1.1.124", "remote_link_ip": "10.1.1.125"}

// recorded returns the dataset's ls_link messages that carry linkMatch.
func recorded(t *testing.T) [][]byte {
	t.Helper()
	var out [][]byte
	err := dataset.EachMessage(filepath.Join(datasetDir, dataset.FileName("ls_link")), func(l []byte) error {
		ok, err := matches(l, linkMatch)
		if ok {
			out = append(out, append([]byte(nil), l...))
		}
		return err
	})
	if err != nil || len(out) == 0 {
		t.Fatalf("fixture link not in dataset: %v", err)
	}
	return out
}

func TestScenarioLinkDownThenUp(t *testing.T) {
	scn := &Scenario{Events: []Event{
		{At: Duration(8 * time.Second), Topic: "ls_link", Action: "add", Match: linkMatch}, // listed first, plays second
		{At: Duration(5 * time.Second), Topic: "ls_link", Action: "del", Match: linkMatch},
	}}
	if err := scn.Validate(); err != nil {
		t.Fatal(err)
	}
	bus, clock := newFakes()
	if err := run(t, bus, clock, Options{Loops: 1, Scenario: scn}); err != nil {
		t.Fatal(err)
	}
	orig := recorded(t)
	events := bus.got[datasetMessages:]
	if len(events) != 2*len(orig) {
		t.Fatalf("%d scenario messages, want %d", len(events), 2*len(orig))
	}
	if got := clock.sleeps; len(got) != 2 || got[0] != 5*time.Second || got[1] != 3*time.Second {
		t.Fatalf("sleeps %v, want [5s 3s]", got)
	}
	for i, m := range events {
		want, action := orig[i%len(orig)], "del"
		if i >= len(orig) {
			action = "add"
		}
		var edited []byte
		var err error
		if action == "del" {
			edited, err = dataset.Withdrawal("ls_link", want) // no link IDs, as GoBMP sends it
		} else {
			edited, err = dataset.SetStringField(want, "action", action)
		}
		if err != nil {
			t.Fatal(err)
		}
		if m.subject != "gobmp.parsed.ls_link" || string(m.data) != string(edited) {
			t.Fatalf("scenario message %d is not the recorded link with action %q", i, action)
		}
	}
}

func TestScenarioEventMatchingNothingFails(t *testing.T) {
	scn := &Scenario{Events: []Event{{Topic: "ls_link", Action: "del", Match: map[string]any{"local_link_ip": "192.0.2.1"}}}}
	bus, clock := newFakes()
	if err := run(t, bus, clock, Options{Loops: 1, Scenario: scn}); err == nil || !strings.Contains(err.Error(), "no ls_link message matches") {
		t.Fatalf("got %v", err)
	}
}

func TestScenarioPlaysOnlyAfterTheFirstPass(t *testing.T) {
	scn := &Scenario{Events: []Event{{Topic: "ls_link", Action: "del", Match: linkMatch}}}
	bus, clock := newFakes()
	if err := run(t, bus, clock, Options{Loops: 2, Scenario: scn}); err != nil {
		t.Fatal(err)
	}
	if want := 2*datasetMessages + len(recorded(t)); len(bus.got) != want {
		t.Fatalf("published %d, want %d: the scenario should play once", len(bus.got), want)
	}
}

func TestScenarioValidation(t *testing.T) {
	ok := Event{Topic: "ls_link", Action: "del", Match: map[string]any{"a": 1}}
	tests := []struct {
		name   string
		mutate func(e *Event)
		want   string
	}{
		{"negative offset", func(e *Event) { e.At = -1 }, "negative"},
		{"unknown topic", func(e *Event) { e.Topic = "ls_nodes" }, "unknown topic"},
		{"bad action", func(e *Event) { e.Action = "update" }, "add or del"},
		{"empty match", func(e *Event) { e.Match = nil }, "match is empty"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := ok
			tc.mutate(&e)
			err := (&Scenario{Events: []Event{e}}).Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	if err := (&Scenario{Events: []Event{ok}}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadScenario(t *testing.T) {
	write := func(body string) string {
		p := filepath.Join(t.TempDir(), "s.yaml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	s, err := LoadScenario(write("events:\n  - at: 10s\n    topic: ls_link\n    action: del\n    match:\n      local_link_id: 8\n"))
	if err != nil || len(s.Events) != 1 || s.Events[0].At != Duration(10*time.Second) {
		t.Fatalf("got %+v, %v", s, err)
	}
	for name, body := range map[string]string{
		"unknown key":  "events:\n  - at: 1s\n    topic: ls_link\n    action: del\n    match: {a: 1}\n    extra: 1\n",
		"bad duration": "events:\n  - at: soon\n    topic: ls_link\n    action: del\n    match: {a: 1}\n",
	} {
		if _, err := LoadScenario(write(body)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestMatchComparesDecodedValues(t *testing.T) {
	msg := []byte(`{"local_link_id":8,"name":"x","nested":{"a":1}}`)
	for _, tc := range []struct {
		want map[string]any
		ok   bool
	}{
		{map[string]any{"local_link_id": 8}, true},
		{map[string]any{"local_link_id": 8, "name": "x"}, true},
		{map[string]any{"local_link_id": 9}, false},
		{map[string]any{"absent": 1}, false},
	} {
		if got, err := matches(msg, tc.want); err != nil || got != tc.ok {
			t.Errorf("matches(%v) = %v, %v; want %v", tc.want, got, err, tc.ok)
		}
	}
}
