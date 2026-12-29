// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package generator

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/segmentrouting/ddte/internal/dataset"
)

const sevenNode = "../datasets/srv6-labs-7-node"

func gen7(t *testing.T) (*Topology, *Params, *Dataset) {
	t.Helper()
	topo, err := LoadContainerlab(filepath.Join(sevenNode, "topology.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := LoadParams(filepath.Join(sevenNode, "params.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := Generate(topo, p)
	if err != nil {
		t.Fatal(err)
	}
	return topo, p, d
}

// checkAgainstDerivedCounts writes d and checks the manifest, which the
// generator computes from the topology, against counts derived from the
// messages by the code that checks recorded datasets.
func checkAgainstDerivedCounts(t *testing.T, d *Dataset) string {
	t.Helper()
	dir := t.TempDir()
	if err := d.Write(dir); err != nil {
		t.Fatal(err)
	}
	counts, err := dataset.TopicCounts(filepath.Join(dir, "gobmp"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(counts, d.Manifest.Topics) {
		t.Errorf("topic counts %v, manifest says %v", counts, d.Manifest.Topics)
	}
	model, err := dataset.ComputeModel(filepath.Join(dir, "gobmp"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(model, d.Manifest.Model) {
		t.Errorf("model derived from messages %+v, manifest says %+v", model, d.Manifest.Model)
	}
	return dir
}

func TestSevenNodeManifestMatchesItsMessages(t *testing.T) {
	_, _, d := gen7(t)
	checkAgainstDerivedCounts(t, d)
	m := d.Manifest.Model
	if m.IGPRouters != 7 || m.ISISLinks.MT0 != 18 || m.ISISLinks.MT2 != 18 || m.ISISLinksWithoutDelay != 4 {
		t.Errorf("unexpected counts for 7 routers and 9 links: %+v", m)
	}
}

// The committed generated datasets must be what the generator produces from the
// topology and params files beside them.
func TestCommittedDatasetsAreReproducible(t *testing.T) {
	// The inputs of most datasets sit beside them; the end-to-end lab's are the
	// lab's own files, which also drive its routers' scripts.
	for _, c := range []struct{ name, inputs string }{
		{"srv6-labs-7-node", ""}, {"srv6-labs-7-node-parallel", ""}, {"ddte-7-node", ""}, {"srv6-labs-5-node", filepath.Join("..", "e2e")},
	} {
		name := c.name
		t.Run(name, func(t *testing.T) {
			committed := filepath.Join("..", "datasets", name)
			inputs := c.inputs
			if inputs == "" {
				inputs = committed
			}
			topo, err := LoadContainerlab(filepath.Join(inputs, "topology.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			p, err := LoadParams(filepath.Join(inputs, "params.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			d, err := Generate(topo, p)
			if err != nil {
				t.Fatal(err)
			}
			checkAgainstDerivedCounts(t, d)
			dir := t.TempDir()
			if err := d.Write(dir); err != nil {
				t.Fatal(err)
			}
			for _, rel := range append([]string{"manifest.yaml"}, gobmpFiles()...) {
				got, err := os.ReadFile(filepath.Join(dir, rel))
				if err != nil {
					t.Fatal(err)
				}
				want, err := os.ReadFile(filepath.Join(committed, rel))
				if err != nil {
					t.Fatalf("%v; regenerate with lab/tools/gendataset", err)
				}
				if !bytes.Equal(got, want) {
					t.Errorf("%s differs from the committed file; regenerate it with lab/tools/gendataset", rel)
				}
			}
		})
	}
}

func gobmpFiles() []string {
	var out []string
	for _, tp := range dataset.Topics() {
		out = append(out, filepath.Join("gobmp", dataset.FileName(tp.Name)))
	}
	return out
}

func TestGenerateIsDeterministic(t *testing.T) {
	_, _, a := gen7(t)
	_, _, b := gen7(t)
	if !reflect.DeepEqual(a.Messages, b.Messages) {
		t.Fatal("two runs differ")
	}
}

// decode reads every message of a topic from a generated dataset.
func decode(t *testing.T, d *Dataset, topic string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, m := range d.Messages[topic] {
		var v map[string]any
		if err := json.Unmarshal(m, &v); err != nil {
			t.Fatalf("%s: %v", topic, err)
		}
		out = append(out, v)
	}
	return out
}

func TestMissingDelayIsAbsentNotZero(t *testing.T) {
	_, _, d := gen7(t)
	noDelay := 0
	for _, l := range decode(t, d, "ls_link") {
		_, hasDelay := l["unidir_link_delay"]
		_, hasRange := l["unidir_link_delay_min_max"]
		onNoDelayLink := (l["igp_router_id"] == "0000.0000.0004" && l["remote_igp_router_id"] == "0000.0000.0007") ||
			(l["igp_router_id"] == "0000.0000.0007" && l["remote_igp_router_id"] == "0000.0000.0004")
		if onNoDelayLink {
			noDelay++
			if hasDelay || hasRange {
				t.Errorf("a link with no delay carries one: %v", l)
			}
			if asla, ok := l["app_spec_link_attr"]; ok {
				t.Errorf("a link with no delay and no affinity has an ASLA: %v", asla)
			}
		} else if !hasDelay {
			t.Errorf("a link with a delay does not carry it: %v", l["local_link_ip"])
		}
	}
	if noDelay != 4 {
		t.Errorf("found %d messages on the no-delay link, want 4", noDelay)
	}
}

// subTLV returns the decoded value of an ASLA sub-TLV, or nil.
func subTLV(t *testing.T, link map[string]any, typ float64) []uint32 {
	t.Helper()
	asla, _ := link["app_spec_link_attr"].([]any)
	if len(asla) == 0 {
		return nil
	}
	a := asla[0].(map[string]any)
	if a["std_app_id_bit_mask"] != "EAAAAA==" {
		t.Errorf("ASLA is not for the Flex-Algo application bit: %v", a["std_app_id_bit_mask"])
	}
	for _, s := range a["sub_tlvs"].([]any) {
		s := s.(map[string]any)
		if s["sub_tlv_type"] != typ {
			continue
		}
		b, err := base64.StdEncoding.DecodeString(s["sub_tlv_value"].(string))
		if err != nil {
			t.Fatal(err)
		}
		var out []uint32
		for i := 0; i+4 <= len(b); i += 4 {
			out = append(out, binary.BigEndian.Uint32(b[i:]))
		}
		return out
	}
	return nil
}

func TestAffinityAndDelayEncoding(t *testing.T) {
	_, _, d := gen7(t)
	var seen int
	for _, l := range decode(t, d, "ls_link") {
		pair := l["igp_router_id"].(string) + ">" + l["remote_igp_router_id"].(string)
		if pair == "0000.0000.0002>0000.0000.0003" { // affinity 2, delay 500
			seen++
			if got := subTLV(t, l, 1088); !reflect.DeepEqual(got, []uint32{2}) {
				t.Errorf("admin group %v, want [2]", got)
			}
			if got := subTLV(t, l, 1173); !reflect.DeepEqual(got, []uint32{2}) {
				t.Errorf("extended admin group %v, want [2]", got)
			}
			if got := subTLV(t, l, 1115); !reflect.DeepEqual(got, []uint32{500, 500}) {
				t.Errorf("min/max delay %v, want [500 500]", got)
			}
			if l["unidir_link_delay"] != float64(500) {
				t.Errorf("unidir_link_delay %v", l["unidir_link_delay"])
			}
		}
		if pair == "0000.0000.0001>0000.0000.0002" { // defaults only: delay, no affinity
			if subTLV(t, l, 1088) != nil || subTLV(t, l, 1173) != nil {
				t.Error("a link without an affinity advertises one")
			}
			if got := subTLV(t, l, 1115); !reflect.DeepEqual(got, []uint32{10, 10}) {
				t.Errorf("default delay %v, want [10 10]", got)
			}
		}
	}
	if seen != 2 { // MT0 and MT2
		t.Errorf("saw the 02>03 link %d times, want 2", seen)
	}
}

func TestEveryLinkIsReportedBothWaysInBothTopologies(t *testing.T) {
	_, _, d := gen7(t)
	type key struct {
		mt            int
		local, remote string
		lid, rid      float64
	}
	seen := map[key]bool{}
	for _, l := range decode(t, d, "ls_link") {
		mt := 0
		if m, ok := l["mt_id_tlv"].(map[string]any); ok {
			mt = int(m["mt_id"].(float64))
		}
		k := key{mt, l["igp_router_id"].(string), l["remote_igp_router_id"].(string), l["local_link_id"].(float64), l["remote_link_id"].(float64)}
		if seen[k] {
			t.Errorf("duplicate link message %+v", k)
		}
		seen[k] = true
		if l["max_link_bw_kbps"] != float64(1_000_000) {
			t.Errorf("1 Gb/s should be 1000000 kbps, got %v", l["max_link_bw_kbps"])
		}
		if (mt == 2) != (l["srv6_endx_sid"] != nil) {
			t.Errorf("uA SIDs belong on MT2 links only: mt=%d", mt)
		}
	}
	for k := range seen {
		if !seen[key{k.mt, k.remote, k.local, k.rid, k.lid}] {
			t.Errorf("link %+v has no reverse direction", k)
		}
	}
}

func TestSIDsAreUniqueAndPerAlgorithm(t *testing.T) {
	_, _, d := gen7(t)
	all := map[string]bool{}
	add := func(sid string) {
		if all[sid] {
			t.Errorf("SID %s is used twice", sid)
		}
		all[sid] = true
	}
	for _, s := range decode(t, d, "ls_srv6_sid") {
		add(s["srv6_sid"].(string))
		algo := int(s["srv6_endpoint_behavior"].(map[string]any)["algo"].(float64))
		block := map[int]string{0: "fc00:0:", 128: "fc00:1:", 129: "fc00:2:"}[algo]
		if !strings.HasPrefix(s["srv6_sid"].(string), block) {
			t.Errorf("algorithm %d SID %v is not in block %s", algo, s["srv6_sid"], block)
		}
	}
	for _, l := range decode(t, d, "ls_link") {
		for _, e := range asSlice(l["srv6_endx_sid"]) {
			e := e.(map[string]any)
			add(l["igp_router_id"].(string) + "/" + e["sid"].(string)) // a uA SID is unique per node
		}
	}
	if x := decode(t, d, "ls_srv6_sid")[0]["srv6_sid"]; x != "fc00:0:1::" {
		t.Errorf("first uN SID %v, want fc00:0:1::", x)
	}
}

func asSlice(v any) []any { s, _ := v.([]any); return s }

func TestPrefixesCoverLoopbacksLocatorsAndLinkSubnets(t *testing.T) {
	_, _, d := gen7(t)
	counts := map[int]int{}
	for _, p := range decode(t, d, "ls_prefix") {
		counts[int(p["prefix_len"].(float64))]++
		if p["prefix_len"] == float64(48) {
			loc := p["srv6_locator"].(map[string]any)
			if _, ok := loc["algo"]; !ok {
				t.Error("locator without an algorithm")
			}
		}
	}
	// per router: one IPv4 and one IPv6 loopback, three locators; per link: two
	// ends each advertising a /31 and a /127.
	want := map[int]int{32: 7, 128: 7, 48: 21, 31: 18, 127: 18}
	if !reflect.DeepEqual(counts, want) {
		t.Errorf("prefix lengths %v, want %v", counts, want)
	}
}

func TestTimestampsAreFixedAndIncreasing(t *testing.T) {
	_, p, d := gen7(t)
	prev := p.Timestamp.Add(-time.Nanosecond)
	for _, topic := range []string{"ls_node", "ls_prefix", "ls_link", "ls_srv6_sid"} {
		for _, m := range decode(t, d, topic) {
			ts, err := time.Parse(time.RFC3339Nano, m["timestamp"].(string))
			if err != nil {
				t.Fatal(err)
			}
			if topic == "ls_node" && ts.Before(prev) {
				t.Fatal("timestamps went backwards")
			}
			prev = ts
			if m["action"] != "add" {
				t.Fatalf("action %v", m["action"])
			}
		}
	}
	if first := decode(t, d, "ls_node")[0]["timestamp"]; first != "2026-01-01T00:00:00Z" {
		t.Errorf("first timestamp %v", first)
	}
}

func TestNodeCarriesAlgorithmsAndFlexAlgoDefinitions(t *testing.T) {
	_, _, d := gen7(t)
	n := decode(t, d, "ls_node")[0]
	if !reflect.DeepEqual(n["sr_algorithm"], []any{0.0, 1.0, 128.0, 129.0}) {
		t.Errorf("sr_algorithm %v", n["sr_algorithm"])
	}
	defs := n["flex_algo_definition"].([]any)
	if len(defs) != 2 || defs[1].(map[string]any)["sub_tlv"].(map[string]any)["include_any"].([]any)[0] != 4.0 {
		t.Errorf("flex_algo_definition %v", defs)
	}
	if n["name"] != "xrd01" || n["igp_router_id"] != "0000.0000.0001" {
		t.Errorf("node identity %v %v", n["name"], n["igp_router_id"])
	}
}

func TestSyntheticTopologiesAgreeWithDerivedCounts(t *testing.T) {
	ring, err := Ring(40)
	if err != nil {
		t.Fatal(err)
	}
	grid, err := Grid(6, 7)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		topo         *Topology
		nodes, links int
	}{{ring, 40, 40}, {grid, 42, 6*6 + 7*5}} {
		p, err := LoadParams("")
		if err != nil {
			t.Fatal(err)
		}
		d, err := Generate(tc.topo, p)
		if err != nil {
			t.Fatal(err)
		}
		checkAgainstDerivedCounts(t, d)
		if len(tc.topo.Nodes) != tc.nodes || len(tc.topo.Links) != tc.links {
			t.Errorf("%s: %d nodes %d links, want %d and %d", tc.topo.Name, len(tc.topo.Nodes), len(tc.topo.Links), tc.nodes, tc.links)
		}
	}
	if _, err := Ring(2); err == nil {
		t.Error("a ring of 2 should be rejected")
	}
}

func TestParallelLinksNeedInterfacesToBeOverridden(t *testing.T) {
	topo := &Topology{Name: "par", Nodes: []string{"a", "b"}, Links: []Link{{"a", "e1", "b", "e1"}, {"a", "e2", "b", "e2"}}}
	p, _ := LoadParams("")
	p.Links = []LinkOverride{{Endpoints: [2]string{"a", "b"}}}
	if _, err := Generate(topo, p); err == nil || !strings.Contains(err.Error(), "more than one link") {
		t.Errorf("ambiguous override: got %v", err)
	}
	delay := uint32(77)
	p.Links = []LinkOverride{{Endpoints: [2]string{"a:e2", "b:e2"}, LinkParams: LinkParams{DelayUS: &delay}}}
	d, err := Generate(topo, p)
	if err != nil {
		t.Fatal(err)
	}
	var with77, without int
	for _, l := range decode(t, d, "ls_link") {
		if l["unidir_link_delay"] == float64(77) {
			with77++
		} else {
			without++
		}
	}
	if with77 != 4 || without != 4 { // one link: two directions, two topologies
		t.Errorf("override hit %d messages and missed %d, want 4 and 4", with77, without)
	}
}

func TestInvalidParamsAndTopologies(t *testing.T) {
	write := func(name, body string) string {
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	paramCases := map[string]string{
		"unknown key":            "colour: red\n",
		"duplicate algorithm":    "algorithms:\n  - {id: 128}\n  - {id: 128}\n",
		"algorithm out of range": "algorithms:\n  - {id: 5}\n",
		"bad block":              "sid_block: xyz\n",
		"delay and no_delay":     "defaults: {delay_us: 5, no_delay: true}\n",
		"fractional kbps":        "defaults: {bandwidth_bps: 1500}\n",
	}
	for name, body := range paramCases {
		if _, err := LoadParams(write("p.yaml", body)); err == nil {
			t.Errorf("params %s: expected an error", name)
		}
	}
	topoCases := map[string]string{
		"three endpoints":  "topology:\n  nodes: {a: {}, b: {}}\n  links:\n    - endpoints: [\"a:1\", \"b:1\", \"a:2\"]\n",
		"undeclared node":  "topology:\n  nodes: {a: {}, b: {}}\n  links:\n    - endpoints: [\"a:1\", \"c:1\"]\n",
		"no interface":     "topology:\n  nodes: {a: {}, b: {}}\n  links:\n    - endpoints: [\"a\", \"b:1\"]\n",
		"reused interface": "topology:\n  nodes: {a: {}, b: {}, c: {}}\n  links:\n    - endpoints: [\"a:1\", \"b:1\"]\n    - endpoints: [\"a:1\", \"c:1\"]\n",
		"no nodes":         "topology:\n  links: []\n",
	}
	for name, body := range topoCases {
		if _, err := LoadContainerlab(write("t.yaml", body)); err == nil {
			t.Errorf("topology %s: expected an error", name)
		}
	}
	// An override naming a link that does not exist is an error, not ignored.
	topo, _ := Ring(3)
	p, _ := LoadParams("")
	p.Links = []LinkOverride{{Endpoints: [2]string{"r1", "r9"}}}
	if _, err := Generate(topo, p); err == nil || !strings.Contains(err.Error(), "matches no link") {
		t.Errorf("got %v", err)
	}
}

// A generated message must not carry a field that GoBMP never sent: the
// topology service is written against GoBMP's shape.
func TestGeneratedFieldsExistInTheRecordedDataset(t *testing.T) {
	_, _, d := gen7(t)
	for _, topic := range []string{"ls_node", "ls_link", "ls_prefix", "ls_srv6_sid"} {
		known := map[string]bool{}
		err := dataset.EachMessage(filepath.Join("../datasets/srv6-labs-22/gobmp", dataset.FileName(topic)), func(l []byte) error {
			var m map[string]json.RawMessage
			if err := json.Unmarshal(l, &m); err != nil {
				return err
			}
			for k := range m {
				known[k] = true
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range decode(t, d, topic) {
			for k := range m {
				if !known[k] {
					t.Errorf("%s: generated field %q does not appear in srv6-labs-22", topic, k)
				}
			}
		}
	}
}
