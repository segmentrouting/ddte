// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package slfeed_test

import (
	"strings"
	"testing"

	"github.com/segmentrouting/ddte/internal/teagent/slfeed"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestParseRouters(t *testing.T) {
	for _, tc := range []struct {
		name  string
		items []string
		want  int
		err   string
	}{
		{"two", []string{"r05=10.0.0.5:57777", "r06=[2001:db8::6]:57777"}, 2, ""},
		{"none", nil, 0, ""},
		{"no address", []string{"r05"}, 0, "NAME=HOST:PORT"},
		{"no port", []string{"r05=10.0.0.5"}, 0, "r05"},
		{"bad name", []string{"r 05=10.0.0.5:1"}, 0, "NAME=HOST:PORT"},
		{"twice", []string{"r05=a:1", "r05=b:1"}, 0, "twice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rs, err := slfeed.ParseRouters(tc.items)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || len(rs) != tc.want {
				t.Fatalf("%d routers, %v", len(rs), err)
			}
		})
	}
}

func TestSettingsBuild(t *testing.T) {
	base := slfeed.Settings{Routers: []string{"r05=127.0.0.1:57777", "xr-06=192.0.2.6:57777"}, Insecure: true, AllowNonLoopback: true}
	shared := map[string]string{slfeed.UsernameEnv: "lab", slfeed.PasswordEnv: "pw"}

	t.Run("one login for all, a router's own overrides it", func(t *testing.T) {
		s := base
		s.Insecure, s.SkipVerify = false, true
		e := map[string]string{slfeed.UsernameEnv: "lab", slfeed.PasswordEnv: "pw", "DDTE_TE_AGENT_SL_XR_06_USERNAME": "other", "DDTE_TE_AGENT_SL_XR_06_PASSWORD": "pw2"}
		rs, err := s.Build(env(e))
		if err != nil {
			t.Fatal(err)
		}
		if rs[0].Username != "lab" || rs[0].Password != "pw" || rs[1].Username != "other" || rs[1].Password != "pw2" {
			t.Errorf("logins are wrong: %v", rs)
		}
		if rs[0].TLS == nil {
			t.Error("no TLS config")
		}
	})
	t.Run("half a login", func(t *testing.T) {
		s := base
		s.Insecure = false
		s.SkipVerify = true
		for _, e := range []map[string]string{
			{slfeed.UsernameEnv: "lab"},
			{"DDTE_TE_AGENT_SL_R05_PASSWORD": "pw"},
		} {
			if _, err := s.Build(env(e)); err == nil || !strings.Contains(err.Error(), "together") {
				t.Errorf("err = %v", err)
			}
		}
	})
	t.Run("plaintext off loopback needs allow-non-loopback", func(t *testing.T) {
		s := base
		s.AllowNonLoopback = false
		if _, err := s.Build(env(nil)); err == nil || !strings.Contains(err.Error(), "allow-non-loopback") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("plaintext off loopback never carries a login", func(t *testing.T) {
		if _, err := base.Build(env(shared)); err == nil || !strings.Contains(err.Error(), "never sent over plaintext") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("plaintext off loopback without a login is allowed", func(t *testing.T) {
		if _, err := base.Build(env(nil)); err != nil {
			t.Error(err)
		}
	})
	t.Run("plaintext on loopback carries a login", func(t *testing.T) {
		s := slfeed.Settings{Routers: []string{"r05=127.0.0.1:57777"}, Insecure: true}
		rs, err := s.Build(env(shared))
		if err != nil || rs[0].TLS != nil || rs[0].Username != "lab" {
			t.Errorf("%v %v", rs, err)
		}
	})
	t.Run("a domain override", func(t *testing.T) {
		s := base
		s.Domains = []string{"r05=7"}
		rs, err := s.Build(env(nil))
		if err != nil || rs[0].Domain == nil || *rs[0].Domain != 7 || rs[1].Domain != nil {
			t.Errorf("%v %v", rs, err)
		}
		for _, bad := range []string{"r05", "r05=x", "nobody=1", "r05=4294967296"} {
			s.Domains = []string{bad}
			if _, err := s.Build(env(nil)); err == nil {
				t.Errorf("domain %q was accepted", bad)
			}
		}
	})
	t.Run("TLS pairs and conflicts", func(t *testing.T) {
		for name, s := range map[string]slfeed.Settings{
			"cert without key":       {Routers: base.Routers, TLSCert: "c.pem"},
			"skip-verify with a CA":  {Routers: base.Routers, SkipVerify: true, TLSCA: "ca.pem"},
			"insecure with a CA":     {Routers: base.Routers, Insecure: true, AllowNonLoopback: true, TLSCA: "ca.pem"},
			"insecure, skip-verify":  {Routers: base.Routers, Insecure: true, SkipVerify: true},
			"a CA that is not there": {Routers: base.Routers, TLSCA: "/nonexistent/ca.pem"},
		} {
			if _, err := s.Build(env(nil)); err == nil {
				t.Errorf("%s was accepted", name)
			}
		}
	})
}

func TestSettingsConfigNeedsARouter(t *testing.T) {
	if _, err := (slfeed.Settings{}).Config(env(nil), nil); err == nil {
		t.Error("no routers was accepted")
	}
	if (slfeed.Settings{}).Enabled() || !(slfeed.Settings{Routers: []string{"a=b:1"}}).Enabled() {
		t.Error("Enabled is wrong")
	}
}
