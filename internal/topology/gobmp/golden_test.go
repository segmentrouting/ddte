// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package gobmp

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/segmentrouting/ddte/internal/dataset"
	"github.com/segmentrouting/ddte/internal/topology"
)

// The golden files pin the normalized output byte for byte, so a change to how
// the normalizer is built cannot change what the platform publishes. Run
// `go test ./internal/topology/gobmp -run Golden -update` only when the output
// is meant to change, and review the diff.
var update = flag.Bool("update", false, "rewrite the golden files")

// canonical renders a message as JSON with a fixed key order and spacing.
// protojson's own spacing is deliberately unstable between builds.
func canonical(t *testing.T, m proto.Message) string {
	t.Helper()
	raw, err := protojson.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(v) // map keys are sorted
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// dump writes the elements in the order Elements returns them, one per line.
func dump(t *testing.T, n *Normalizer) string {
	t.Helper()
	var b strings.Builder
	for _, e := range n.Elements() {
		b.WriteString(canonical(t, e))
		b.WriteByte('\n')
	}
	return b.String()
}

func dumpChanges(t *testing.T, ch []topology.Change) string {
	t.Helper()
	var b strings.Builder
	for _, c := range ch {
		fmt.Fprintf(&b, "%s %s %s %s\n", c.Op, c.Source, c.ObservedAt.UTC().Format("2006-01-02T15:04:05.000000000Z"), canonical(t, c.Element))
	}
	return b.String()
}

func dumpCounts(n *Normalizer) string {
	c := n.Counts()
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%s %d\n", k, c[k])
	}
	return b.String()
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, []byte(got)) {
		// Find the first differing line, which is easier to read than two files.
		wl, gl := strings.Split(string(want), "\n"), strings.Split(got, "\n")
		for i := 0; i < len(wl) && i < len(gl); i++ {
			if wl[i] != gl[i] {
				t.Fatalf("%s differs at line %d:\n want %s\n  got %s", name, i+1, wl[i], gl[i])
			}
		}
		t.Fatalf("%s differs: %d lines, want %d", name, len(gl), len(wl))
	}
}

// TestGoldenDatasets normalizes each dataset and compares every element, in
// order, with the recorded output, and the change stream of the whole feed.
func TestGoldenDatasets(t *testing.T) {
	for _, name := range append([]string{"srv6-labs-5-node"}, datasets...) {
		t.Run(name, func(t *testing.T) {
			n := New(nil)
			ch := feed(t, n, load(t, name))
			golden(t, name+".elements", dump(t, n)+"counts\n"+dumpCounts(n))
			// Applied as one batch, the net change is the same elements.
			b := New(nil)
			net, err := b.ApplyBatch(load(t, name))
			if err != nil {
				t.Fatal(err)
			}
			if dump(t, b) != dump(t, n) {
				t.Fatal("a batch gave different elements from message by message")
			}
			golden(t, name+".changes", dumpChanges(t, net))
			if len(ch) == 0 {
				t.Fatal("no changes")
			}
		})
	}
}

// TestGoldenLiveWithdrawals plays the live-withdrawal fixtures and a link-down
// of every r03-r04 record of the 7-node dataset, as the replay collector
// would, and records the changes and the links after each message.
func TestGoldenLiveWithdrawals(t *testing.T) {
	var out strings.Builder
	step := func(n *Normalizer, label string, m topology.Message) {
		t.Helper()
		ch, err := n.Apply(m)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		fmt.Fprintf(&out, "## %s\n%s", label, dumpChanges(t, ch))
	}

	n := New(nil)
	step(n, "node r03", node(r03, 2, ""))
	step(n, "node r04", node(r04, 2, ""))
	add := fixture(t, "add_r04_r03_mt2.json")
	step(n, "captured add, r04 end", msg("ls_link", string(add)))
	step(n, "captured add, r03 end", msg("ls_link", string(fromTheOtherEnd(t, add))))
	step(n, "captured del, r03 end", msg("ls_link", string(fixture(t, "del_r03_r04_mt2.json"))))
	step(n, "the same del again", msg("ls_link", string(fixture(t, "del_r03_r04_mt2.json"))))
	out.WriteString("## state\n" + dump(t, n) + "## counts\n" + dumpCounts(n))

	n = New(nil)
	for _, m := range load(t, "ddte-7-node") {
		if _, err := n.Apply(m); err != nil {
			t.Fatal(err)
		}
	}
	var adds []topology.Message
	for _, m := range load(t, "ddte-7-node") {
		if m.Topic != "ls_link" {
			continue
		}
		var r lsLink
		if err := json.Unmarshal(m.Payload, &r); err != nil {
			t.Fatal(err)
		}
		if r.IGPRouterID+r.RemoteIGPRouterID == r03+r04 || r.IGPRouterID+r.RemoteIGPRouterID == r04+r03 {
			adds = append(adds, m)
		}
	}
	for i, m := range adds {
		del, err := dataset.Withdrawal("ls_link", m.Payload)
		if err != nil {
			t.Fatal(err)
		}
		step(n, fmt.Sprintf("7-node withdraw %d", i+1), msg("ls_link", string(del)))
	}
	for i, m := range adds {
		step(n, fmt.Sprintf("7-node restore %d", i+1), m)
	}
	out.WriteString("## state\n" + dump(t, n) + "## counts\n" + dumpCounts(n))
	golden(t, "live-withdrawals.golden", out.String())
}

// TestGoldenSources covers what the datasets do not: a router in both IS-IS
// levels, SIDs at each level and their withdrawal, a prefix at both levels, a
// BGP session with and without an EPE link, a peer down, and the messages
// that are left out.
func TestGoldenSources(t *testing.T) {
	const (
		a, b = "0000.0000.0001", "0000.0000.0002"
	)
	var out strings.Builder
	n := New(nil)
	step := func(label string, m topology.Message) {
		t.Helper()
		ch, err := n.Apply(m)
		if err != nil {
			fmt.Fprintf(&out, "## %s\nerror: %v\n", label, err)
			return
		}
		fmt.Fprintf(&out, "## %s\n%s", label, dumpChanges(t, ch))
	}
	nd := func(id string, proto int, name string) string {
		return `{"action":"add","timestamp":"2026-12-30T10:00:00.5Z","domain_id":0,"igp_router_id":"` + id + `","router_id":"10.0.0.` + id[len(id)-1:] + `","protocol_id":` + itoa(proto) +
			`,"name":"` + name + `","asn":65000,"area_id":"49.0001","mt_id_tlv":[{"mt_id":0},{"mt_id":2}],"sr_algorithm":[0,128],` +
			`"node_msd":[{"msd_type":1,"msd_value":5},{"msd_type":1,"msd_value":6}],"srv6_capabilities_tlv":{"flags":0},` +
			`"flex_algo_definition":[{"flex_algo":128,"metric_type":1,"calculation_type":0,"priority":100,"sub_tlv":{"include_any":[1,2],"exclude_any":[4]}}]}`
	}
	step("node a level 1", msg("ls_node", nd(a, 1, "alpha")))
	step("node a level 2", msg("ls_node", nd(a, 2, "alpha2")))
	step("node b level 2", msg("ls_node", nd(b, 2, "beta")))
	step("node a level 1 again", msg("ls_node", nd(a, 1, "alpha")))
	sid := func(proto int, action string) string {
		return `{"action":"` + action + `","domain_id":0,"igp_router_id":"` + a + `","protocol_id":` + itoa(proto) +
			`,"srv6_sid":"fc00:0:1::","mt_id_tlv":{"mt_id":2},"srv6_endpoint_behavior":{"algo":0,"endpoint_behavior":48},` +
			`"srv6_sid_structure":{"locator_block_length":32,"locator_node_length":16,"function_length":0,"argument_length":0}}`
	}
	step("sid level 1", msg("ls_srv6_sid", sid(1, "add")))
	step("sid level 2", msg("ls_srv6_sid", sid(2, "add")))
	step("sid level 2 withdrawn", msg("ls_srv6_sid", sid(2, "del")))
	lk := func(action string, from, to string, extra string) string {
		return `{"action":"` + action + `","timestamp":"2026-12-30T10:00:01Z","domain_id":0,"protocol_id":2,"igp_router_id":"` + from + `","remote_igp_router_id":"` + to +
			`","mt_id_tlv":{"mt_id":2},"local_link_id":9,"remote_link_id":8,"local_link_ip":"2001:db8::1","remote_link_ip":"2001:db8::2","igp_metric":10` + extra + `}`
	}
	asla := `,"max_link_bw_kbps":10000000,"unidir_link_delay":150,"unidir_link_delay_min_max":[100,200],"unidir_delay_variation":7,` +
		`"ls_adjacency_sid":[{"sid":24001}],` +
		`"srv6_endx_sid":[{"endpoint_behavior":57,"algorithm":0,"weight":1,"sid":"fc00:0:1:e001::","flags":{"b_flag":false},"sub_tlvs":[{"type":1252,"locator_block_length":32,"locator_node_length":16,"function_length":16,"argument_length":0}]},` +
		`{"endpoint_behavior":57,"algorithm":128,"weight":1,"sid":"fc00:0:1:e002::","flags":{"b_flag":true}}],` +
		`"app_spec_link_attr":[{"std_app_id_bit_mask":"EA==","ud_app_id_bit_mask":"AAA=","sub_tlvs":[` +
		`{"sub_tlv_type":1088,"sub_tlv_value":"AAAAAQ=="},{"sub_tlv_type":1092,"sub_tlv_value":"AAAAFA=="},` +
		`{"sub_tlv_type":1115,"sub_tlv_value":"AQAAZwEAAMg="},{"sub_tlv_type":1173,"sub_tlv_value":"AAAAAgAAAAQ="},{"sub_tlv_type":1096,"sub_tlv_value":"AAAAZQ=="}]}]`
	step("link a to b", msg("ls_link", lk("add", a, b, asla)))
	step("link a to b, level 1 too", msg("ls_link", strings.Replace(lk("add", a, b, ""), `"protocol_id":2`, `"protocol_id":1`, 1)))
	step("link without ids, unmatched del", msg("ls_link", `{"action":"del","domain_id":0,"protocol_id":2,"igp_router_id":"`+a+`","remote_igp_router_id":"`+b+`","local_link_ip":"2001:db8::99","remote_link_ip":"2001:db8::2"}`))
	pfx := func(proto int, action, extra string) string {
		return `{"action":"` + action + `","timestamp":"2026-12-30T10:00:02Z","domain_id":0,"protocol_id":` + itoa(proto) + `,"igp_router_id":"` + a +
			`","prefix":"fc00:0:1::","prefix_len":48,"prefix_attr_tlvs":{"flags":{"r_flag":false},"ls_prefix_sid":[{"algo":0,"prefix_sid":16001}],"source_router_id":"10.0.0.1"}` + extra + `}`
	}
	step("locator prefix level 2", msg("ls_prefix", pfx(2, "add", `,"srv6_locator":{"metric":20}`)))
	step("same prefix level 1", msg("ls_prefix", pfx(1, "add", `,"prefix_metric":30`)))
	step("loopback prefix", msg("ls_prefix", `{"action":"add","domain_id":0,"protocol_id":2,"igp_router_id":"`+a+`","prefix":"10.0.0.1","prefix_len":32}`))
	step("prefix withdrawn", msg("ls_prefix", pfx(1, "del", "")))
	epe := func(action string) string {
		return `{"action":"` + action + `","domain_id":0,"protocol_id":7,"bgp_router_id":"10.0.0.1","bgp_remote_router_id":"192.0.2.9","local_node_asn":65000,"remote_node_asn":65100,` +
			`"local_link_ip":"192.0.2.1","remote_link_ip":"192.0.2.9","peer_node_sid":{"sid":28000}}`
	}
	sess := func(action string) string {
		return `{"action":"` + action + `","router_ip":"10.0.0.1","local_asn":65000,"remote_asn":65100,"local_ip":"192.0.2.1","remote_ip":"192.0.2.9","local_bgp_id":"10.0.0.1","remote_bgp_id":"192.0.2.9"}`
	}
	step("peer session", msg("peer", sess("add")))
	step("epe link", msg("ls_link", epe("add")))
	step("peer down, other router", msg("peer", `{"action":"down","router_ip":"10.9.9.9","remote_ip":"192.0.2.9"}`))
	step("peer down", msg("peer", `{"action":"down","router_ip":"10.0.0.1","remote_ip":"192.0.2.9"}`))
	step("epe link withdrawn", msg("ls_link", epe("del")))
	step("peer session again", msg("peer", sess("add")))
	step("peer session withdrawn", msg("peer", sess("del")))
	step("ibgp session", msg("peer", strings.Replace(sess("add"), `"remote_asn":65100`, `"remote_asn":65000`, 1)))
	step("incomplete peer", msg("peer", `{"action":"add","local_ip":"1.1.1.1"}`))
	step("not igp link", msg("ls_link", `{"action":"add","protocol_id":4,"igp_router_id":"a","remote_igp_router_id":"b"}`))
	step("bgp node", msg("ls_node", `{"action":"add","protocol_id":7,"igp_router_id":"a"}`))
	step("unhandled topic", msg("unicast_prefix_v6", `{"action":"add"}`))
	step("not json", msg("ls_node", `{`))
	out.WriteString("## state before the nodes are withdrawn\n" + dump(t, n))
	step("node a withdrawn at level 1", msg("ls_node", strings.Replace(nd(a, 1, "alpha"), `"add"`, `"del"`, 1)))
	step("node a withdrawn at level 2", msg("ls_node", strings.Replace(nd(a, 2, "alpha2"), `"add"`, `"del"`, 1)))
	out.WriteString("## state\n" + dump(t, n) + "## counts\n" + dumpCounts(n))
	golden(t, "sources.golden", out.String())
}
