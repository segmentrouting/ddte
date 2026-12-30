// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package slfeed

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/segmentrouting/ddte/internal/config"
	"github.com/segmentrouting/ddte/internal/slapi"
)

// The environment variables of the router login. The login comes from the
// environment only, never a flag or a file, and is never logged.
const (
	// UsernameEnv and PasswordEnv are the login for every router.
	UsernameEnv = "DDTE_TE_AGENT_SL_USERNAME"
	PasswordEnv = "DDTE_TE_AGENT_SL_PASSWORD"
)

// RouterUsernameEnv is the variable that overrides the username for one
// router: DDTE_TE_AGENT_SL_<NAME>_USERNAME, with the name in upper case and its
// dashes as underscores.
func RouterUsernameEnv(name string) string { return "DDTE_TE_AGENT_SL_" + envName(name) + "_USERNAME" }

// RouterPasswordEnv is RouterUsernameEnv for the password.
func RouterPasswordEnv(name string) string { return "DDTE_TE_AGENT_SL_" + envName(name) + "_PASSWORD" }

func envName(name string) string { return strings.ToUpper(strings.ReplaceAll(name, "-", "_")) }

var routerName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Settings are the feed's settings as the agent's flags, environment and file
// give them.
type Settings struct {
	// Routers are NAME=ADDR, one per router. Two or more make the feed
	// tolerate the loss of one; one is allowed for a lab.
	Routers []string
	// Domains are NAME=ID: the domain ID to give a router's entries in place of
	// the one its instance ID carries.
	Domains []string
	// TLSCA verifies the routers' certificates (the system roots if empty);
	// TLSCert and TLSKey are the agent's client certificate for them.
	TLSCA, TLSCert, TLSKey string
	// SkipVerify accepts any router certificate: for labs, and warned about at
	// startup.
	SkipVerify bool
	// Insecure is plaintext to the routers, for labs: it reaches a router off
	// loopback only with AllowNonLoopback, and never carries a login there.
	Insecure         bool
	AllowNonLoopback bool
	// Resubscribe, HoldDown and Keepalive are zero for the defaults.
	Resubscribe, HoldDown, Keepalive time.Duration
}

// Enabled reports whether any router is configured.
func (s Settings) Enabled() bool { return len(s.Routers) > 0 }

// ParseRouters parses NAME=ADDR items.
func ParseRouters(items []string) ([]Router, error) {
	var out []Router
	seen := map[string]bool{}
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		name, addr, ok := strings.Cut(item, "=")
		if !ok || !routerName.MatchString(name) {
			return nil, fmt.Errorf("sl-router %q: want NAME=HOST:PORT, with a name of letters, digits, - and _", item)
		}
		if _, _, err := net.SplitHostPort(addr); err != nil {
			return nil, fmt.Errorf("sl-router %q: %w", name, err)
		}
		if seen[name] {
			return nil, fmt.Errorf("sl-router %q is listed twice", name)
		}
		seen[name] = true
		out = append(out, Router{Name: name, Addr: addr})
	}
	return out, nil
}

// Build turns the settings into routers with their TLS, domain overrides and
// logins. getenv reads the logins.
func (s Settings) Build(getenv func(string) string) ([]Router, error) {
	rs, err := ParseRouters(s.Routers)
	if err != nil {
		return nil, err
	}
	domains := map[string]uint32{}
	for _, d := range s.Domains {
		name, v, ok := strings.Cut(strings.TrimSpace(d), "=")
		id, perr := strconv.ParseUint(v, 10, 32)
		if !ok || perr != nil {
			return nil, fmt.Errorf("sl-domain %q: want NAME=ID, with a domain ID that fits 32 bits", d)
		}
		found := false
		for _, r := range rs {
			found = found || r.Name == name
		}
		if !found {
			return nil, fmt.Errorf("sl-domain %q names a router that is not an sl-router", d)
		}
		domains[name] = uint32(id)
	}
	if (s.TLSCert == "") != (s.TLSKey == "") {
		return nil, errors.New("sl-tls-cert and sl-tls-key go together")
	}
	if s.SkipVerify && (s.Insecure || s.TLSCA != "") {
		return nil, errors.New("sl-tls-skip-verify conflicts with sl-insecure and sl-tls-ca")
	}
	if s.Insecure && (s.TLSCA != "" || s.TLSCert != "") {
		return nil, errors.New("sl-insecure conflicts with the sl-tls settings")
	}
	tlsConf, err := slapi.Config{SLTLSCA: s.TLSCA, SLTLSCert: s.TLSCert, SLTLSKey: s.TLSKey, SLSkipVerify: s.SkipVerify, SLInsecure: s.Insecure}.SLTLSConfig()
	if err != nil {
		return nil, fmt.Errorf("sl-tls: %w", err)
	}
	for i := range rs {
		r := &rs[i]
		r.TLS = tlsConf
		if id, ok := domains[r.Name]; ok {
			r.Domain = &id
		}
		if r.Username, r.Password, err = login(getenv, r.Name); err != nil {
			return nil, err
		}
		if s.Insecure {
			host, _, _ := net.SplitHostPort(r.Addr)
			if !config.IsLoopback(host) {
				if !s.AllowNonLoopback {
					return nil, fmt.Errorf("sl-router %s (%s) is not loopback; sl-insecure needs allow-non-loopback for it", r.Name, r.Addr)
				}
				if r.Username != "" {
					return nil, fmt.Errorf("sl-router %s (%s): a router login is never sent over plaintext off loopback", r.Name, r.Addr)
				}
			}
		}
	}
	return rs, nil
}

// login finds a router's login: its own variables if either is set (and then
// both are needed), else the shared ones.
func login(getenv func(string) string, name string) (user, pass string, err error) {
	u, p := getenv(RouterUsernameEnv(name)), getenv(RouterPasswordEnv(name))
	if u != "" || p != "" {
		if u == "" || p == "" {
			return "", "", fmt.Errorf("%s and %s must be set together", RouterUsernameEnv(name), RouterPasswordEnv(name))
		}
		return u, p, nil
	}
	u, p = getenv(UsernameEnv), getenv(PasswordEnv)
	if (u == "") != (p == "") {
		return "", "", fmt.Errorf("%s and %s must be set together", UsernameEnv, PasswordEnv)
	}
	return u, p, nil
}

// Config builds the feed's configuration.
func (s Settings) Config(getenv func(string) string, log *slog.Logger) (Config, error) {
	rs, err := s.Build(getenv)
	if err != nil {
		return Config{}, err
	}
	if len(rs) == 0 {
		return Config{}, errors.New("no sl-router is configured")
	}
	return Config{Routers: rs, Resubscribe: s.Resubscribe, HoldDown: s.HoldDown, KeepaliveTime: s.Keepalive, Log: log}, nil
}
