// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package agentlinux

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func files(m map[string]string) func(string) ([]byte, error) {
	return func(p string) ([]byte, error) {
		if v, ok := m[p]; ok {
			return []byte(v), nil
		}
		return nil, errors.New("no such file " + p)
	}
}

func TestParseConfig(t *testing.T) {
	tok := map[string]string{TokenEnv: "dummy"}
	tests := []struct {
		name  string
		args  []string
		env   map[string]string
		files map[string]string
		check func(*testing.T, Config)
		err   string
	}{
		{name: "defaults", args: []string{"-dev", "-routes-file", "r.yaml"}, env: tok, check: func(t *testing.T, c Config) {
			if !slices.Equal(c.Agents, []string{"127.0.0.1:8444"}) || c.MaxSIDDepth != 8 || c.DefaultTable != 254 || c.RouteProtocol != 201 ||
				c.RetryInterval != 10*time.Second || !slices.Equal(c.EncapFlavors, []string{"h-encaps-red", "h-encaps"}) {
				t.Errorf("%+v", c)
			}
			if c.Token != "dummy" {
				t.Error("the token was not read from the environment")
			}
		}},
		{name: "flags beat the environment beat the file", args: []string{"-dev", "-config", "c.yaml", "-max-sid-depth", "4"},
			env:   map[string]string{TokenEnv: "dummy", "DDTE_AGENT_LINUX_MAX_SID_DEPTH": "5", "DDTE_AGENT_LINUX_ENDPOINT_NAME": "from-env"},
			files: map[string]string{"c.yaml": "routes-file: r.yaml\nmax-sid-depth: 6\nendpoint-name: from-file\nagents: [\"127.0.0.1:1\", \"127.0.0.1:2\"]\n"},
			check: func(t *testing.T, c Config) {
				if c.MaxSIDDepth != 4 || c.EndpointName != "from-env" || !slices.Equal(c.Agents, []string{"127.0.0.1:1", "127.0.0.1:2"}) {
					t.Errorf("%+v", c)
				}
			}},
		{name: "a list as a flag", args: []string{"-dev", "-routes-file", "r.yaml", "-agents", "127.0.0.1:1, [::1]:2", "-source-addresses", "fc00::1,10.0.0.1"}, env: tok,
			check: func(t *testing.T, c Config) {
				if !slices.Equal(c.Agents, []string{"127.0.0.1:1", "[::1]:2"}) || !slices.Equal(c.SourceAddresses, []string{"fc00::1", "10.0.0.1"}) {
					t.Errorf("%+v", c)
				}
			}},
		{name: "outside dev mode mTLS is required", args: []string{"-routes-file", "r.yaml"}, env: tok, err: "needs mTLS"},
		{name: "mTLS outside dev mode needs no token and any address", args: []string{"-routes-file", "r.yaml", "-agents", "10.0.0.5:8444", "-tls-ca", "ca", "-tls-cert", "c", "-tls-key", "k"},
			check: func(t *testing.T, c Config) {
				if !c.tlsFiles().Complete() || c.Dev {
					t.Errorf("%+v", c)
				}
			}},
		{name: "part of a client certificate", args: []string{"-dev", "-routes-file", "r.yaml", "-tls-cert", "c"}, env: tok, err: "go together"},
		{name: "the token is required", args: []string{"-dev", "-routes-file", "r.yaml"}, err: TokenEnv},
		{name: "a routes file is required", args: []string{"-dev"}, env: tok, err: "routes-file"},
		{name: "a non-loopback agent is refused", args: []string{"-dev", "-routes-file", "r.yaml", "-agents", "10.0.0.5:8444"}, env: tok, err: "not loopback"},
		{name: "a wildcard is not loopback", args: []string{"-dev", "-routes-file", "r.yaml", "-agents", ":8444"}, env: tok, err: "not loopback"},
		{name: "unless allowed", args: []string{"-dev", "-routes-file", "r.yaml", "-agents", "10.0.0.5:8444", "-allow-non-loopback"}, env: tok},
		{name: "an agent address needs a port", args: []string{"-dev", "-routes-file", "r.yaml", "-agents", "127.0.0.1"}, env: tok, err: "agent"},
		{name: "an unknown flavor", args: []string{"-dev", "-routes-file", "r.yaml", "-encap-flavors", "h-encaps-l2"}, env: tok, err: "encap-flavors"},
		{name: "a bad source address", args: []string{"-dev", "-routes-file", "r.yaml", "-source-addresses", "nope"}, env: tok, err: "source-addresses"},
		{name: "a bad table", args: []string{"-dev", "-routes-file", "r.yaml", "-default-table", "255"}, env: tok, err: "table"},
		{name: "a bad protocol", args: []string{"-dev", "-routes-file", "r.yaml", "-route-protocol", "300"}, env: tok, err: "route-protocol"},
		{name: "a bad retry interval", args: []string{"-dev", "-routes-file", "r.yaml", "-retry-interval", "0s"}, env: tok, err: "retry-interval"},
		{name: "an unknown key in the file", args: []string{"-dev", "-config", "c.yaml"}, env: tok, files: map[string]string{"c.yaml": "routes-fil: x\n"}, err: "routes-fil"},
		{name: "the token cannot come from the file", args: []string{"-dev", "-config", "c.yaml"}, env: tok, files: map[string]string{"c.yaml": "routes-file: r.yaml\nToken: abc\n"}, err: "Token"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := ParseConfig(tc.args, env(tc.env), files(tc.files), io.Discard)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("error %v, want one containing %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.check != nil {
				tc.check(t, c)
			}
		})
	}
}

func TestTheTokenIsNeverInTheErrorText(t *testing.T) {
	_, err := ParseConfig([]string{"-dev", "-routes-file", "r.yaml", "-agents", "10.0.0.5:8444"}, env(map[string]string{TokenEnv: "secret-value"}), files(nil), io.Discard)
	if err == nil || strings.Contains(err.Error(), "secret-value") {
		t.Errorf("error %v", err)
	}
}

func TestLoadRoutes(t *testing.T) {
	good := `
routes:
  - name: to-berlin
    address: fc00:0:107::1
    intent_template: low-latency
    bandwidth-bps: 1000000
    source: fc00:0:1::1
  - name: to-net
    prefix: 2001:db8:5::7/32
    intent_template: gold
    interface: eth2
    table: 100
  - name: to-llm
    service: llm
    intent_template: gold
`
	rs, err := LoadRoutes("r.yaml", files(map[string]string{"r.yaml": good}), "eth1", 254)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 3 {
		t.Fatalf("%d routes", len(rs))
	}
	if rs[0].Interface != "eth1" || rs[0].Table != 254 || rs[0].BandwidthBps == nil || *rs[0].BandwidthBps != 1_000_000 || rs[0].Address.String() != "fc00:0:107::1" {
		t.Errorf("route 0: %+v", rs[0])
	}
	if rs[1].Interface != "eth2" || rs[1].Table != 100 || rs[1].Prefix.String() != "2001:db8::/32" {
		t.Errorf("route 1 (the prefix must be masked): %+v", rs[1])
	}
	if rs[2].Service != "llm" {
		t.Errorf("route 2: %+v", rs[2])
	}

	bad := map[string]string{
		"two destinations":     "routes:\n- {name: a, address: fc00::1, prefix: fc00::/32, intent_template: p}\n",
		"no destination":       "routes:\n- {name: a, intent_template: p}\n",
		"no intent template":   "routes:\n- {name: a, address: fc00::1}\n",
		"a bad address":        "routes:\n- {name: a, address: nope, intent_template: p}\n",
		"a bad prefix":         "routes:\n- {name: a, prefix: fc00::/200, intent_template: p}\n",
		"a default route":      "routes:\n- {name: a, prefix: '::/0', intent_template: p}\n",
		"a bad name":           "routes:\n- {name: A_b, address: fc00::1, intent_template: p}\n",
		"an empty name":        "routes:\n- {address: fc00::1, intent_template: p}\n",
		"a repeated name":      "routes:\n- {name: a, address: fc00::1, intent_template: p}\n- {name: a, address: fc00::2, intent_template: p}\n",
		"a bad source":         "routes:\n- {name: a, address: fc00::1, intent_template: p, source: x}\n",
		"a bad table":          "routes:\n- {name: a, address: fc00::1, intent_template: p, table: 255}\n",
		"an unknown key":       "routes:\n- {name: a, address: fc00::1, intent_template: p, colour: red}\n",
		"a service with space": "routes:\n- {name: a, service: 'a b', intent_template: p}\n",
	}
	for name, body := range bad {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadRoutes("r.yaml", files(map[string]string{"r.yaml": body}), "eth1", 254); err == nil {
				t.Error("accepted")
			}
		})
	}
	t.Run("no interface anywhere", func(t *testing.T) {
		if _, err := LoadRoutes("r.yaml", files(map[string]string{"r.yaml": "routes:\n- {name: a, address: fc00::1, intent_template: p}\n"}), "", 254); err == nil {
			t.Error("accepted")
		}
	})
	t.Run("an empty file is no routes", func(t *testing.T) {
		rs, err := LoadRoutes("r.yaml", files(map[string]string{"r.yaml": ""}), "eth1", 254)
		if err != nil || len(rs) != 0 {
			t.Errorf("%v, %v", rs, err)
		}
	})
	t.Run("a missing file", func(t *testing.T) {
		if _, err := LoadRoutes("nope.yaml", files(nil), "eth1", 254); err == nil {
			t.Error("accepted")
		}
	})
}
