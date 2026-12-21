// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package labgen

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/segmentrouting/ddte/internal/dataset"
	"github.com/segmentrouting/ddte/lab/generator"
)

const e2eDir = "../e2e"

func plan(t *testing.T) *generator.Plan {
	t.Helper()
	topo, err := generator.LoadContainerlab(filepath.Join(e2eDir, "topology.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := generator.LoadParams(filepath.Join(e2eDir, "params.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	pl, err := generator.BuildPlan(topo, p)
	if err != nil {
		t.Fatal(err)
	}
	return pl
}

func scripts(t *testing.T) map[string]string {
	t.Helper()
	s, err := Scripts(plan(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The committed scripts are what the generator writes.
func TestCommittedScriptsAreReproducible(t *testing.T) {
	got := scripts(t)
	if len(got) != 7 {
		t.Fatalf("%d scripts, want 5 routers and 2 hosts", len(got))
	}
	for name, want := range got {
		have, err := os.ReadFile(filepath.Join(e2eDir, "nodes", name+".sh"))
		if err != nil {
			t.Fatalf("%v; regenerate with lab/tools/genlab", err)
		}
		if string(have) != want {
			t.Errorf("nodes/%s.sh differs from what genlab writes; regenerate it", name)
		}
	}
}

// has reports whether a script holds a line.
func has(script, line string) bool {
	for _, l := range strings.Split(script, "\n") {
		if l == line {
			return true
		}
	}
	return false
}

// TestForwardingFollowsEachAlgorithm checks, against paths worked out by hand
// from topology.yaml and params.yaml, that the routers send traffic where each
// algorithm says. The IGP's best path from r1 to r5 is r1-r2-r5 (cost 20, delay
// 10 ms); the lowest-delay one is r1-r3-r4-r5 (cost 30, delay 1.5 ms).
func TestForwardingFollowsEachAlgorithm(t *testing.T) {
	s := scripts(t)
	tests := []struct{ node, line string }{
		// r1: algorithm 0 (IGP metric) goes through r2, algorithm 128 (delay) through r3.
		{"r1", "ip -6 route add fc00:0:5::/48 via 2001:db8:1:1::1 dev eth1"},
		{"r1", "ip -6 route add fc00:1:5::/48 via 2001:db8:1:3::1 dev eth2"},
		{"r1", "ip -6 route add 2001:db8:bb::/64 via 2001:db8:1:1::1 dev eth1"},
		// The same on the way back.
		{"r5", "ip -6 route add fc00:0:1::/48 via 2001:db8:1:2:: dev eth1"},
		{"r5", "ip -6 route add fc00:1:1::/48 via 2001:db8:1:5:: dev eth2"},
		{"r5", "ip -6 route add 2001:db8:aa::/64 via 2001:db8:1:2:: dev eth1"},
		// r3 and r4 are on the delay path in both directions.
		{"r3", "ip -6 route add fc00:1:5::/48 via 2001:db8:1:4::1 dev eth2"},
		{"r4", "ip -6 route add fc00:1:5::/48 via 2001:db8:1:5::1 dev eth2"},
		{"r4", "ip -6 route add fc00:1:1::/48 via 2001:db8:1:4:: dev eth1"},
		// r2 is on the IGP path only.
		{"r2", "ip -6 route add fc00:0:5::/48 via 2001:db8:1:2::1 dev eth2"},
		{"r2", "ip -6 route add fc00:0:1::/48 via 2001:db8:1:1:: dev eth1"},
	}
	for _, tc := range tests {
		if !has(s[tc.node], tc.line) {
			t.Errorf("%s lacks %q", tc.node, tc.line)
		}
	}
	// Nobody routes to the locator of a router it is.
	for _, r := range []string{"r1", "r2", "r3", "r4", "r5"} {
		own := "fc00:0:" + r[1:] + "::/48"
		if strings.Contains(s[r], "route add "+own+" via") {
			t.Errorf("%s routes to its own locator", r)
		}
	}
}

func TestTransitRoutersAreUNAndEndRoutersDecapsulate(t *testing.T) {
	s := scripts(t)
	for _, r := range []string{"r2", "r3", "r4"} {
		for _, loc := range []string{"fc00:0:" + r[1:] + "::/48", "fc00:1:" + r[1:] + "::/48"} {
			want := "ip -6 route add " + loc + " encap seg6local action End flavors next-csid lblen 32 nflen 16 dev sr0"
			if !has(s[r], want) {
				t.Errorf("%s lacks %q", r, want)
			}
		}
		if strings.Contains(s[r], "End.DT6") {
			t.Errorf("%s decapsulates, but it is a transit router", r)
		}
	}
	// r1 and r5 have hosts: their locators decapsulate, because the kernel's End
	// cannot finish a path whose packet has no SRH.
	for _, r := range []string{"r1", "r5"} {
		if !has(s[r], "ip -6 route add fc00:0:"+r[1:]+"::/48 encap seg6local action End.DT6 table 254 dev sr0") {
			t.Errorf("%s does not decapsulate", r)
		}
		if strings.Contains(s[r], "action End flavors") {
			t.Errorf("%s is a uN transit node, but it has a host", r)
		}
	}
}

func TestHostsRouteByDefaultToTheirRouter(t *testing.T) {
	s := scripts(t)
	for host, want := range map[string][]string{
		"host-a": {"ip -6 addr add 2001:db8:aa::2/64 dev eth1 nodad", "ip -6 route add default via 2001:db8:aa::1 dev eth1"},
		"host-b": {"ip -6 addr add 2001:db8:bb::2/64 dev eth1 nodad", "ip -6 route add default via 2001:db8:bb::1 dev eth1"},
	} {
		for _, line := range want {
			if !has(s[host], line) {
				t.Errorf("%s lacks %q", host, line)
			}
		}
		if strings.Contains(s[host], "seg6") {
			t.Errorf("%s programs seg6: that is the Linux agent's job", host)
		}
	}
	if !has(s["r1"], "ip -6 addr add 2001:db8:aa::1/64 dev eth3 nodad") {
		t.Error("r1 does not address its host link")
	}
}

// The locators in the scripts are the SIDs the dataset advertises: the same
// plan writes both, and this checks that it does.
func TestScriptsUseTheDatasetsSIDs(t *testing.T) {
	s := scripts(t)
	re := regexp.MustCompile(`ip -6 route add (\S+)/48 encap seg6local`)
	got := map[string]map[string]bool{} // router -> locator
	for r, script := range s {
		got[r] = map[string]bool{}
		for _, m := range re.FindAllStringSubmatch(script, -1) {
			got[r][m[1]] = true
		}
	}
	err := dataset.EachMessage(filepath.Join("..", "datasets", "srv6-labs-5-node", "gobmp", dataset.FileName("ls_srv6_sid")), func(b []byte) error {
		var m struct {
			IGPRouterID string `json:"igp_router_id"`
			SID         string `json:"srv6_sid"`
		}
		if err := json.Unmarshal(b, &m); err != nil {
			return err
		}
		router := "r" + strings.TrimLeft(strings.TrimPrefix(m.IGPRouterID, "0000.0000."), "0")
		if !got[router][m.SID] {
			return fmt.Errorf("the dataset says %s owns %s, which its script does not install", router, m.SID)
		}
		delete(got[router], m.SID)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for r, left := range got {
		if len(left) != 0 {
			t.Errorf("%s installs SIDs the dataset does not advertise: %v", r, left)
		}
	}
}

// Equal-cost paths become one multipath route.
func TestEqualCostPathsAreMultipath(t *testing.T) {
	topo, err := generator.Ring(4)
	if err != nil {
		t.Fatal(err)
	}
	p, err := generator.LoadParams("")
	if err != nil {
		t.Fatal(err)
	}
	pl, err := generator.BuildPlan(topo, p)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Scripts(pl)
	if err != nil {
		t.Fatal(err)
	}
	// r1 reaches r3 over r2 or r4 at the same cost.
	var found bool
	for _, l := range strings.Split(s["r1"], "\n") {
		if strings.HasPrefix(l, "ip -6 route add fc00:0:3::/48 nexthop via") && strings.Count(l, "nexthop") == 2 {
			found = true
		}
	}
	if !found {
		t.Errorf("no multipath route to r3 in:\n%s", s["r1"])
	}
}

func TestAnAlgorithmThatCannotUseALinkRoutesAround(t *testing.T) {
	pl := plan(t)
	// Algorithm 128 reaches r5 over delay; remove the delay of r3-r4 and the
	// algorithm can no longer use that link, so it goes the other way.
	for i, l := range pl.Links {
		if l.A == "r3" && l.B == "r4" {
			pl.Links[i].DelayUS = nil
		}
	}
	s, err := Scripts(pl)
	if err != nil {
		t.Fatal(err)
	}
	if !has(s["r1"], "ip -6 route add fc00:1:5::/48 via 2001:db8:1:1::1 dev eth1") {
		t.Errorf("r1 did not route around the link with no delay:\n%s", s["r1"])
	}
}

func TestAnAlgorithmWithAnAffinityMaskUsesOnlyMatchingLinks(t *testing.T) {
	pl := plan(t)
	pl.Algorithms[1].IncludeAny = 4
	for i := range pl.Links {
		pl.Links[i].Affinity = 0
		if pl.Links[i].A == "r1" && pl.Links[i].B == "r2" || pl.Links[i].A == "r2" {
			pl.Links[i].Affinity = 4
		}
	}
	s, err := Scripts(pl)
	if err != nil {
		t.Fatal(err)
	}
	if !has(s["r1"], "ip -6 route add fc00:1:5::/48 via 2001:db8:1:1::1 dev eth1") {
		t.Errorf("algorithm 128 must use the r1-r2-r5 links that carry its affinity:\n%s", s["r1"])
	}
	if strings.Contains(s["r1"], "fc00:1:4::/48") {
		t.Error("r1 routes to r4 in an algorithm that excludes the way there")
	}
}

func TestAnUnsupportedMetricTypeIsRefused(t *testing.T) {
	pl := plan(t)
	pl.Algorithms[1].MetricType = 2
	if _, err := Scripts(pl); err == nil {
		t.Error("accepted")
	}
}
