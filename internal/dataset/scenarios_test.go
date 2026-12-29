// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package dataset

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// These tests check the scenario files against each other and against the
// dataset. They need no Python: the oracle's output is committed, and a CI job
// re-runs the oracle and fails if the committed file is stale.
//
// What they establish: every hand-derived carrier, when a router follows it,
// walks the oracle's chosen path and no other; it uses the fewest SIDs that
// can do so; and the SIDs it names exist in the dataset.

// scenarioSets are the datasets that carry TE scenarios, with the number of
// requests each must have.
var scenarioSets = []struct {
	name         string
	minRequests  int
	maxRequests  int
	hasParallels bool // whether the dataset has two links between one pair of routers
}{
	{"srv6-labs-22", 12, 15, false},
	{"srv6-labs-7-node-parallel", 7, 15, true},
	{"ddte-7-node", 6, 15, true},
}

func scenarioDir(set string) string { return "../../lab/datasets/" + set + "/scenarios" }

type scenarioRequest struct {
	ID             string `json:"id"`
	Source         string `json:"source"`
	Destination    string `json:"destination"`
	IntentTemplate struct {
		Algorithm int    `json:"algorithm"`
		Exact     string `json:"exact"`
	} `json:"intent_template"`
	Headend struct {
		UsidModes []string `json:"usid_modes"`
	} `json:"headend"`
	Covers []string `json:"covers"`
}

type scenarioHop struct {
	From         string `json:"from"`
	To           string `json:"to"`
	LocalLinkID  int    `json:"local_link_id"`
	RemoteLinkID int    `json:"remote_link_id"`
	Cost         int    `json:"cost"`
}

type scenarioPath struct {
	Nodes []string      `json:"nodes"`
	Hops  []scenarioHop `json:"hops"`
	Cost  int           `json:"cost"`
}

type scenarioSegment struct {
	From     int `json:"from_index"`
	To       int `json:"to_index"`
	PathCost int `json:"path_cost"`
	Shortest int `json:"shortest_cost"`
	Count    int `json:"shortest_path_count"`
	// AllValid is whether every shortest path between the two routers satisfies
	// the request's constraints. A uN is only safe when it does.
	AllValid bool `json:"all_shortest_valid"`
	// Parallel is whether a hop of the segment is over a pair of routers that
	// have more than one link.
	Parallel bool `json:"crosses_parallel_links"`
}

type scenarioResult struct {
	ID       string            `json:"id"`
	Metric   string            `json:"metric"`
	NoPath   bool              `json:"no_path"`
	Paths    []scenarioPath    `json:"paths"`
	Chosen   scenarioPath      `json:"chosen"`
	Segments []scenarioSegment `json:"segment_costs"`
}

type scenarioSID struct {
	Kind        string `json:"kind"`
	Node        string `json:"node"`
	LocalLinkID int    `json:"local_link_id"`
	Protected   bool   `json:"protected"`
	SID         string `json:"sid"`
}

type scenarioCarrier struct {
	Algorithm int           `json:"algorithm"`
	Carrier   string        `json:"carrier"`
	SIDs      []scenarioSID `json:"sids"`
}

type scenarioExpectation struct {
	ID          string            `json:"id"`
	Source      string            `json:"source"`
	Destination string            `json:"destination"`
	Error       string            `json:"error"`
	Carriers    []scenarioCarrier `json:"carriers"`
}

func readScenario[T any](t *testing.T, set, name, field string) []T {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(scenarioDir(set), name))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var out []T
	if err := json.Unmarshal(doc[field], &out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out
}

// scenarioDataset is what the scenario tests need from gobmp/: SIDs and links, by
// router name.
type scenarioDataset struct {
	idByName map[string]string
	un       map[string]string            // "node/algo" to the uN SID
	ua       map[string]string            // "node/link/algo/protected" to the uA SID
	links    map[string]scenarioLinkAttrs // "from/lid/to/rid"
}

type scenarioLinkAttrs struct {
	igp   int
	delay *int
}

func loadScenarioDataset(t *testing.T, set string) scenarioDataset {
	t.Helper()
	dir := "../../lab/datasets/" + set + "/gobmp"
	d := scenarioDataset{idByName: map[string]string{}, un: map[string]string{}, ua: map[string]string{}, links: map[string]scenarioLinkAttrs{}}
	nameByID := map[string]string{}
	each := func(topic string, fn func(m map[string]json.RawMessage)) {
		err := EachMessage(filepath.Join(dir, FileName(topic)), func(line []byte) error {
			var m map[string]json.RawMessage
			if err := json.Unmarshal(line, &m); err != nil {
				return err
			}
			fn(m)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	get := func(m map[string]json.RawMessage, key string, v any) bool {
		raw, ok := m[key]
		if !ok {
			return false
		}
		if err := json.Unmarshal(raw, v); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		return true
	}
	each("ls_node", func(m map[string]json.RawMessage) {
		var name, id string
		get(m, "name", &name)
		get(m, "igp_router_id", &id)
		d.idByName[name], nameByID[id] = id, name
	})
	each("ls_srv6_sid", func(m map[string]json.RawMessage) {
		var id, sid string
		get(m, "igp_router_id", &id)
		get(m, "srv6_sid", &sid)
		var raw struct {
			Algo             int `json:"algo"`
			EndpointBehavior int `json:"endpoint_behavior"`
		}
		get(m, "srv6_endpoint_behavior", &raw)
		if raw.EndpointBehavior == 48 {
			d.un[fmt.Sprintf("%s/%d", nameByID[id], raw.Algo)] = sid
		}
	})
	each("ls_link", func(m map[string]json.RawMessage) {
		var proto, lid, rid, igp int
		var from, to string
		var mt struct {
			MT int `json:"mt_id"`
		}
		get(m, "protocol_id", &proto)
		get(m, "mt_id_tlv", &mt)
		if (proto != 1 && proto != 2) || mt.MT != 2 {
			return
		}
		get(m, "igp_router_id", &from)
		get(m, "remote_igp_router_id", &to)
		get(m, "local_link_id", &lid)
		get(m, "remote_link_id", &rid)
		get(m, "igp_metric", &igp)
		attrs := scenarioLinkAttrs{igp: igp}
		var delay int
		if get(m, "unidir_link_delay", &delay) {
			attrs.delay = &delay
		}
		d.links[fmt.Sprintf("%s/%d/%s/%d", nameByID[from], lid, nameByID[to], rid)] = attrs
		var endx []struct {
			Algorithm int    `json:"algorithm"`
			SID       string `json:"sid"`
			Flags     struct {
				B bool `json:"b_flag"`
			} `json:"flags"`
		}
		get(m, "srv6_endx_sid", &endx)
		for _, e := range endx {
			d.ua[fmt.Sprintf("%s/%d/%d/%t", nameByID[from], lid, e.Algorithm, e.Flags.B)] = e.SID
		}
	})
	return d
}

// feasible reports whether a uN for the segment's far end reproduces the path:
// the path must be a shortest path between its ends, every shortest path must
// satisfy the request's constraints (the routers do not know them), and when
// the path must be exact it must be the only one and cross no parallel links,
// because a reservation sits on one link and a uN does not choose among them.
func feasible(s scenarioSegment, exact bool) bool {
	return s.PathCost == s.Shortest && s.AllValid && (!exact || (s.Count == 1 && !s.Parallel))
}

// fewestSIDs is the smallest number of SIDs that carries the path, under
// rules 2 and 3: a uN reaches a later node when the path between them is the
// shortest one (and the only one when the path must be exact); a uA crosses one
// hop that no uN segment can express. The list ends at the destination: with
// its uN, or with a uA whose node decapsulates and forwards the inner packet out
// of the link. It returns -1 when no encoding exists.
func fewestSIDs(n int, segs map[[2]int]scenarioSegment, exact, uaAllowed bool) int {
	const inf = 1 << 20
	byN, byA := make([]int, n), make([]int, n) // reached by a uN, or by a uA
	for i := range byN {
		byN[i], byA[i] = inf, inf
	}
	byN[0] = 0 // the headend needs no uN of its own
	for j := 1; j < n; j++ {
		for i := 0; i < j; i++ {
			from := min(byN[i], byA[i])
			if from >= inf {
				continue
			}
			s := segs[[2]int{i, j}]
			if feasible(s, exact) {
				byN[j] = min(byN[j], from+1)
			} else if j == i+1 && uaAllowed {
				byA[j] = min(byA[j], from+1)
			}
		}
	}
	best := min(byN[n-1], byA[n-1])
	if best >= inf {
		return -1
	}
	return best
}

func TestScenarioFilesAgree(t *testing.T) {
	have := map[string]bool{}
	for _, set := range scenarioSets {
		t.Run(set.name, func(t *testing.T) {
			reqs := readScenario[scenarioRequest](t, set.name, "requests.json", "requests")
			results := readScenario[scenarioResult](t, set.name, "expected_paths.json", "requests")
			expect := readScenario[scenarioExpectation](t, set.name, "expected_carriers.json", "requests")
			if len(reqs) < set.minRequests || len(reqs) > set.maxRequests {
				t.Errorf("%d TE scenarios; expected %d to %d", len(reqs), set.minRequests, set.maxRequests)
			}
			if len(results) != len(reqs) || len(expect) != len(reqs) {
				t.Fatalf("%d requests, %d oracle results, %d expectations", len(reqs), len(results), len(expect))
			}
			ds := loadScenarioDataset(t, set.name)
			if got := ds.hasParallelLinks(); got != set.hasParallels {
				t.Fatalf("dataset has parallel links: %t, want %t", got, set.hasParallels)
			}
			for i, req := range reqs {
				for _, c := range req.Covers {
					if c == "rule 3 (parallel links)" && !set.hasParallels {
						t.Errorf("%s claims to cover parallel links, which %s does not have", req.ID, set.name)
					}
					have[c] = true
				}
				t.Run(req.ID, func(t *testing.T) { checkRequest(t, ds, req, results[i], expect[i]) })
			}
		})
	}

	t.Run("coverage", func(t *testing.T) {
		for _, want := range []string{"rule 1", "rule 2", "rule 3 (parallel links)",
			"rule 3 (hop off the shortest path)", "rule 3 (exact across ECMP)", "rule 5", "rule 6",
			"rule 8", "rule 10", "operator attribute", "missing delay is absent", "no path"} {
			if !have[want] {
				t.Errorf("no TE scenario covers %q", want)
			}
		}
	})
}

func (d scenarioDataset) hasParallelLinks() bool {
	seen := map[string]bool{}
	for k := range d.links {
		parts := strings.Split(k, "/")
		pair := parts[0] + ">" + parts[2]
		if seen[pair] {
			return true
		}
		seen[pair] = true
	}
	return false
}

func checkRequest(t *testing.T, ds scenarioDataset, req scenarioRequest, res scenarioResult, exp scenarioExpectation) {
	t.Helper()
	if res.ID != req.ID || exp.ID != req.ID {
		t.Fatalf("ids differ: request %s, oracle %s, carriers %s", req.ID, res.ID, exp.ID)
	}
	if exp.Source != req.Source || exp.Destination != req.Destination {
		t.Fatalf("the carriers file says %s to %s; the request says %s to %s", exp.Source, exp.Destination, req.Source, req.Destination)
	}
	if res.NoPath {
		if exp.Error != "NO_PATH" {
			t.Fatalf("the oracle finds no path, so the expectation must be NO_PATH, got %q", exp.Error)
		}
		return
	}
	if exp.Error == "NO_PATH" {
		t.Fatal("the oracle finds a path, but NO_PATH is expected")
	}
	checkOraclePaths(t, ds, res)
	exact := req.IntentTemplate.Exact != ""
	segs := map[[2]int]scenarioSegment{}
	for _, s := range res.Segments {
		segs[[2]int{s.From, s.To}] = s
	}
	n := len(res.Chosen.Nodes)
	if exp.Error != "" {
		checkCapabilityError(t, req, exp, n, segs, exact)
		return
	}
	if len(exp.Carriers) != 1 {
		t.Fatalf("%d carriers; every TE scenario fits in one", len(exp.Carriers))
	}
	checkCarrier(t, ds, req, res, exp.Carriers[0], n, segs, exact)
}

// checkOraclePaths checks that every hop the oracle reports is a link in the
// dataset with that cost, and that the chosen path is first by rule 10.
func checkOraclePaths(t *testing.T, ds scenarioDataset, res scenarioResult) {
	t.Helper()
	for _, p := range res.Paths {
		for _, h := range p.Hops {
			l, ok := ds.links[fmt.Sprintf("%s/%d/%s/%d", h.From, h.LocalLinkID, h.To, h.RemoteLinkID)]
			if !ok {
				t.Fatalf("hop %+v is not an IPv6 IS-IS link in gobmp/", h)
			}
			want := l.igp
			if res.Metric == "delay" {
				if l.delay == nil {
					t.Fatalf("hop %+v has no delay in gobmp/, but the path is optimised for delay", h)
				}
				want = *l.delay
			}
			if want != h.Cost {
				t.Errorf("hop %+v costs %d in gobmp/", h, want)
			}
		}
	}
	if !slices.EqualFunc(res.Chosen.Nodes, res.Paths[0].Nodes, func(a, b string) bool { return a == b }) {
		t.Error("the chosen path is not the first listed")
	}
	key := func(p scenarioPath) string { // IGP IDs are fixed width, so strings order like keys
		var ids []string
		for _, n := range p.Nodes {
			ids = append(ids, ds.idByName[n])
		}
		var links []string
		for _, h := range p.Hops {
			links = append(links, fmt.Sprintf("%08d.%08d", h.LocalLinkID, h.RemoteLinkID))
		}
		return strings.Join(ids, ",") + "|" + strings.Join(links, ",")
	}
	for _, p := range res.Paths {
		if p.Cost != res.Chosen.Cost {
			t.Errorf("paths of cost %d and %d are listed together", p.Cost, res.Chosen.Cost)
		}
		if key(p) < key(res.Chosen) {
			t.Errorf("path %v sorts before the chosen one under rule 10", p.Nodes)
		}
	}
}

// slotOf returns the 16-bit field a SID contributes to a carrier.
func slotOf(t *testing.T, s scenarioSID) (uint16, [16]byte) {
	t.Helper()
	a, err := netip.ParseAddr(s.SID)
	if err != nil {
		t.Fatal(err)
	}
	b := a.As16()
	i := 4 // a uN's node field
	if s.Kind == "ua" {
		i = 6 // a uA's function field
	}
	return uint16(b[i])<<8 | uint16(b[i+1]), b
}

func checkCarrier(t *testing.T, ds scenarioDataset, req scenarioRequest, res scenarioResult, c scenarioCarrier, n int, segs map[[2]int]scenarioSegment, exact bool) {
	t.Helper()
	if c.Algorithm != req.IntentTemplate.Algorithm {
		t.Errorf("carrier algorithm %d, request algorithm %d (rule 4)", c.Algorithm, req.IntentTemplate.Algorithm)
	}
	if len(c.SIDs) == 0 || len(c.SIDs) > 6 {
		t.Fatalf("%d SIDs; one carrier holds 1 to 6", len(c.SIDs))
	}

	// Every SID is in the dataset, in the carrier's algorithm.
	var block [4]byte
	var addr [16]byte
	for i, s := range c.SIDs {
		var want string
		switch s.Kind {
		case "un":
			want = ds.un[fmt.Sprintf("%s/%d", s.Node, c.Algorithm)]
		case "ua":
			want = ds.ua[fmt.Sprintf("%s/%d/%d/%t", s.Node, s.LocalLinkID, c.Algorithm, s.Protected)]
		default:
			t.Fatalf("SID %d has kind %q", i, s.Kind)
		}
		if want == "" || want != s.SID {
			t.Errorf("SID %d (%+v) is not in the dataset for algorithm %d; the dataset has %q", i, s, c.Algorithm, want)
		}
		slot, b := slotOf(t, s)
		if i == 0 {
			copy(block[:], b[:4])
		} else if !slices.Equal(block[:], b[:4]) {
			t.Errorf("SID %d is in a different block from SID 0 (rule 4)", i)
		}
		addr[4+2*i], addr[5+2*i] = byte(slot>>8), byte(slot)
	}
	copy(addr[:4], block[:])
	if got, want := netip.AddrFrom16(addr), netip.MustParseAddr(c.Carrier); got != want {
		t.Errorf("carrier is %s, but its SIDs pack to %s", want, got)
	}

	// Rule 6: protected by default; unprotected when a detour would break a
	// compliance constraint.
	for _, s := range c.SIDs {
		if s.Kind == "ua" && s.Protected == (req.IntentTemplate.Exact == "compliance") {
			t.Errorf("uA on link %d is protected=%t under exact=%q (rule 6)", s.LocalLinkID, s.Protected, req.IntentTemplate.Exact)
		}
	}

	// Follow the carrier along the chosen path, as the routers would.
	path, pos := res.Chosen, 0
	for _, s := range c.SIDs {
		switch s.Kind {
		case "un":
			j := slices.Index(path.Nodes, s.Node)
			if j <= pos {
				t.Fatalf("uN of %s is not ahead of position %d on %v", s.Node, pos, path.Nodes)
			}
			if seg := segs[[2]int{pos, j}]; !feasible(seg, exact) {
				t.Fatalf("uN of %s from %s does not reproduce the path: %+v (exact=%t)", s.Node, path.Nodes[pos], seg, exact)
			}
			pos = j
		case "ua":
			if path.Nodes[pos] != s.Node || pos+1 >= len(path.Nodes) || path.Hops[pos].LocalLinkID != s.LocalLinkID {
				t.Fatalf("uA of %s link %d is not the next hop from %s on %v", s.Node, s.LocalLinkID, path.Nodes[pos], path.Nodes)
			}
			if feasible(segs[[2]int{pos, pos + 1}], exact) {
				t.Errorf("uA used for a hop a uN could express (rule 3)")
			}
			pos++
		}
	}
	last := c.SIDs[len(c.SIDs)-1]
	// The carrier ends at the destination: with its uN, or with the uA of the
	// last hop, whose node decapsulates and forwards the inner packet out of the
	// link.
	if pos != n-1 || (last.Kind == "un" && last.Node != req.Destination) {
		t.Errorf("the carrier ends at position %d with %+v; it must end at the destination %s", pos, last, req.Destination)
	}

	// Fewest SIDs (rule 2).
	if fewest := fewestSIDs(n, segs, exact, true); len(c.SIDs) != fewest {
		t.Errorf("%d SIDs, but %d are enough", len(c.SIDs), fewest)
	}
}

// checkCapabilityError checks that a CAPABILITY_INSUFFICIENT expectation is
// earned: the path can be encoded, but not with what the headend declares.
func checkCapabilityError(t *testing.T, req scenarioRequest, exp scenarioExpectation, n int, segs map[[2]int]scenarioSegment, exact bool) {
	t.Helper()
	if exp.Error != "CAPABILITY_INSUFFICIENT" {
		t.Fatalf("unexpected error %q", exp.Error)
	}
	if fewestSIDs(n, segs, exact, true) < 0 {
		t.Fatal("the path cannot be encoded at all, so this is not a capability problem")
	}
	hasUA := slices.Contains(req.Headend.UsidModes, "UA")
	if hasUA || fewestSIDs(n, segs, exact, false) >= 0 {
		t.Error("the headend could encode this path with its declared modes")
	}
}
