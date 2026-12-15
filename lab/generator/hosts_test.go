// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package generator

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const e2eDir = "../e2e"

func loadE2E(t *testing.T) (*Topology, *Params) {
	t.Helper()
	topo, err := LoadContainerlab(filepath.Join(e2eDir, "topology.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := LoadParams(filepath.Join(e2eDir, "params.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return topo, p
}

func TestHostsAreNotRouters(t *testing.T) {
	topo, p := loadE2E(t)
	if got := strings.Join(topo.Nodes, " "); got != "r1 r2 r3 r4 r5" {
		t.Errorf("routers %q: hosts must not be routers", got)
	}
	if len(topo.Links) != 5 || len(topo.Hosts) != 2 {
		t.Errorf("%d links and %d hosts, want 5 and 2", len(topo.Links), len(topo.Hosts))
	}
	d, err := Generate(topo, p)
	if err != nil {
		t.Fatal(err)
	}
	checkAgainstDerivedCounts(t, d)
	if m := d.Manifest.Model; m.IGPRouters != 5 || m.ISISLinks.MT0 != 10 {
		t.Errorf("counts %+v", m)
	}
}

func TestEachRouterAdvertisesItsHostNetwork(t *testing.T) {
	topo, p := loadE2E(t)
	d, err := Generate(topo, p)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"2001:db8:aa::": "0000.0000.0001", "2001:db8:bb::": "0000.0000.0005"}
	for _, m := range decode(t, d, "ls_prefix") {
		pfx, _ := m["prefix"].(string)
		if igp, ok := want[pfx]; ok {
			if m["igp_router_id"] != igp || m["prefix_len"] != float64(64) {
				t.Errorf("%s advertised by %v with length %v, want %s and 64", pfx, m["igp_router_id"], m["prefix_len"], igp)
			}
			delete(want, pfx)
		}
	}
	if len(want) != 0 {
		t.Errorf("stub prefixes never advertised: %v", want)
	}
}

func TestPlan(t *testing.T) {
	topo, p := loadE2E(t)
	pl, err := BuildPlan(topo, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Algorithms) != 2 || pl.Algorithms[1].ID != 128 || pl.Algorithms[1].Block != 1 || pl.Algorithms[1].MetricType != 1 {
		t.Errorf("algorithms %+v", pl.Algorithms)
	}
	if got := pl.Routers[4].Locators[128].String(); pl.Routers[4].Name != "r5" || got != "fc00:1:5::/48" {
		t.Errorf("r5's algorithm 128 locator is %s", got)
	}
	if got := pl.Routers[3].Locators[0].String(); got != "fc00:0:4::/48" {
		t.Errorf("r4's locator is %s", got)
	}
	l := pl.Links[0] // r1:eth1 - r2:eth1
	if l.A != "r1" || l.B != "r2" || l.V6[0].String() != "2001:db8:1:1::" || l.V6[1].String() != "2001:db8:1:1::1" ||
		l.Metric != 10 || l.DelayUS == nil || *l.DelayUS != 5000 {
		t.Errorf("link %+v", l)
	}
	if got := *pl.Links[2].DelayUS; got != 500 {
		t.Errorf("r1-r3 delay %d, want the default 500", got)
	}
	h := pl.Hosts[0]
	if h.Name != "host-a" || h.Router != "r1" || h.RouterAddr != netip.MustParseAddr("2001:db8:aa::1") ||
		h.HostAddr != netip.MustParseAddr("2001:db8:aa::2") || h.Network != netip.MustParsePrefix("2001:db8:aa::/64") {
		t.Errorf("host %+v", h)
	}
}

func writeTopo(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "topology.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestHostTopologyErrors(t *testing.T) {
	const head = "name: x\ntopology:\n  nodes:\n    r1: {}\n    r2: {}\n    h1: {labels: {dsdn.role: host}}\n    h2: {labels: {dsdn.role: host}}\n  links:\n    - endpoints: [\"r1:e1\", \"r2:e1\"]\n"
	tests := map[string]string{
		"a host with no link":           head + "    - endpoints: [\"h1:e1\", \"r1:e2\"]\n",
		"a host with two links":         head + "    - endpoints: [\"h1:e1\", \"r1:e2\"]\n    - endpoints: [\"h1:e2\", \"r2:e2\"]\n    - endpoints: [\"h2:e1\", \"r2:e3\"]\n",
		"two hosts joined":              head + "    - endpoints: [\"h1:e1\", \"h2:e1\"]\n",
		"a router interface used twice": head + "    - endpoints: [\"h1:e1\", \"r1:e1\"]\n    - endpoints: [\"h2:e1\", \"r2:e2\"]\n",
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadContainerlab(writeTopo(t, body)); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func TestStubErrors(t *testing.T) {
	topo, _ := loadE2E(t)
	base := func() *Params {
		p, err := LoadParams(filepath.Join(e2eDir, "params.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Run("a host without a network", func(t *testing.T) {
		p := base()
		p.Stubs = p.Stubs[:1]
		if _, err := Generate(topo, p); err == nil {
			t.Error("accepted")
		}
	})
	t.Run("a network for no host", func(t *testing.T) {
		p := base()
		p.Stubs = append(p.Stubs, Stub{Host: "host-z", Prefix: "2001:db8:cc::/64"})
		if _, err := Generate(topo, p); err == nil {
			t.Error("accepted")
		}
	})
	for name, prefix := range map[string]string{"IPv4": "10.0.0.0/24", "host bits set": "2001:db8:aa::1/64", "too small": "2001:db8:aa::/127", "not a prefix": "nope"} {
		t.Run(name, func(t *testing.T) {
			p := &Params{Stubs: []Stub{{Host: "host-a", Prefix: prefix}}}
			p.applyDefaults()
			if err := p.validate(); err == nil {
				t.Error("accepted")
			}
		})
	}
	t.Run("two networks for one host", func(t *testing.T) {
		p := &Params{Stubs: []Stub{{Host: "host-a", Prefix: "2001:db8:aa::/64"}, {Host: "host-a", Prefix: "2001:db8:ab::/64"}}}
		p.applyDefaults()
		if err := p.validate(); err == nil {
			t.Error("accepted")
		}
	})
}
