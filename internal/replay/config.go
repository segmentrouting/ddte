// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package replay

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the replay collector's configuration. Each key can come from a
// flag, an environment variable (DSDN_REPLAY_<KEY>, dashes as underscores) or
// the config file, in that order of precedence.
type Config struct {
	NATSURL  string  `yaml:"nats-url"`
	Dataset  string  `yaml:"dataset"`
	Rate     float64 `yaml:"rate"`
	Loops    int     `yaml:"loops"`
	Restamp  bool    `yaml:"restamp"`
	Scenario string  `yaml:"scenario"`
	TLSCA    string  `yaml:"tls-ca"`
	TLSCert  string  `yaml:"tls-cert"`
	TLSKey   string  `yaml:"tls-key"`
}

// setter parses one string value into a Config field.
type setter func(c *Config, v string) error

func str(f func(c *Config) *string) setter {
	return func(c *Config, v string) error { *f(c) = v; return nil }
}

// keys lists every setting once; flags, environment and docs derive from it.
var keys = []struct {
	name, usage string
	set         setter
	boolean     bool // a bare -name means true
}{
	{"nats-url", "NATS server URL", str(func(c *Config) *string { return &c.NATSURL }), false},
	{"dataset", "directory holding gobmp.parsed.<topic>.jsonl files", str(func(c *Config) *string { return &c.Dataset }), false},
	{"rate", "most messages per second; 0 is unthrottled", func(c *Config, v string) (err error) {
		c.Rate, err = strconv.ParseFloat(v, 64)
		return err
	}, false},
	{"loops", "times to publish the dataset; 0 loops until stopped", func(c *Config, v string) (err error) {
		c.Loops, err = strconv.Atoi(v)
		return err
	}, false},
	{"restamp", "set each message's timestamp to its publish time", func(c *Config, v string) (err error) {
		c.Restamp, err = strconv.ParseBool(v)
		return err
	}, true},
	{"scenario", "scenario file of timed events", str(func(c *Config) *string { return &c.Scenario }), false},
	{"tls-ca", "CA certificate file for the NATS server", str(func(c *Config) *string { return &c.TLSCA }), false},
	{"tls-cert", "client certificate file", str(func(c *Config) *string { return &c.TLSCert }), false},
	{"tls-key", "client private key file", str(func(c *Config) *string { return &c.TLSKey }), false},
}

const envPrefix = "DSDN_REPLAY_"

func envName(key string) string {
	return envPrefix + strings.ToUpper(strings.ReplaceAll(key, "-", "_"))
}

// ParseConfig builds a Config from command-line arguments, the environment
// and an optional config file. getenv and readFile are parameters so tests
// need neither a real environment nor real files.
func ParseConfig(args []string, getenv func(string) string, readFile func(string) ([]byte, error), usageOut io.Writer) (Config, error) {
	cfg := Config{NATSURL: "nats://127.0.0.1:4222", Dataset: "lab/datasets/srv6-labs-22/gobmp", Loops: 1}

	fromFlags := map[string]string{}
	fs := flag.NewFlagSet("dsdn-replay", flag.ContinueOnError)
	fs.SetOutput(usageOut)
	fs.Func("config", "config file (YAML)", func(v string) error { fromFlags["config"] = v; return nil })
	for _, k := range keys {
		record := func(v string) error {
			if err := k.set(&Config{}, v); err != nil { // reject bad values at parse time
				return err
			}
			fromFlags[k.name] = v
			return nil
		}
		if k.boolean {
			fs.BoolFunc(k.name, k.usage, func(v string) error { return record(v) })
			continue
		}
		fs.Func(k.name, k.usage, record)
	}
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}

	path := fromFlags["config"]
	if path == "" {
		path = getenv(envName("config"))
	}
	if path != "" {
		b, err := readFile(path)
		if err != nil {
			return cfg, err
		}
		dec := yaml.NewDecoder(bytes.NewReader(b))
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
			return cfg, fmt.Errorf("%s: %w", path, err)
		}
	}
	for _, k := range keys {
		if v := getenv(envName(k.name)); v != "" {
			if err := k.set(&cfg, v); err != nil {
				return cfg, fmt.Errorf("%s: %w", envName(k.name), err)
			}
		}
		if v, ok := fromFlags[k.name]; ok {
			if err := k.set(&cfg, v); err != nil {
				return cfg, fmt.Errorf("-%s: %w", k.name, err)
			}
		}
	}
	return cfg, cfg.Validate()
}

// Validate rejects settings that cannot work, or that would send traffic
// unprotected off the machine.
func (c Config) Validate() error {
	if c.Rate < 0 || c.Loops < 0 {
		return errors.New("rate and loops must not be negative")
	}
	if (c.TLSCert == "") != (c.TLSKey == "") {
		return errors.New("tls-cert and tls-key must be set together")
	}
	u, err := url.Parse(c.NATSURL)
	if err != nil {
		return fmt.Errorf("nats-url: %w", err)
	}
	if !c.UsesTLS() && !isLoopback(u.Hostname()) {
		return fmt.Errorf("nats-url %q is not loopback and no TLS is configured; set tls-ca (and tls-cert, tls-key for mTLS)", c.NATSURL)
	}
	return nil
}

// UsesTLS reports whether the connection will be secured.
func (c Config) UsesTLS() bool {
	return c.TLSCA != "" || c.TLSCert != "" || strings.HasPrefix(c.NATSURL, "tls://")
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// TLSConfig builds the client TLS configuration, or nil for plaintext.
func (c Config) TLSConfig() (*tls.Config, error) {
	if !c.UsesTLS() {
		return nil, nil
	}
	t := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.TLSCA != "" {
		pem, err := os.ReadFile(c.TLSCA)
		if err != nil {
			return nil, err
		}
		t.RootCAs = x509.NewCertPool()
		if !t.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s holds no certificate", c.TLSCA)
		}
	}
	if c.TLSCert != "" {
		pair, err := tls.LoadX509KeyPair(c.TLSCert, c.TLSKey)
		if err != nil {
			return nil, err
		}
		t.Certificates = []tls.Certificate{pair}
	}
	return t, nil
}

// SystemClock is the real clock.
type SystemClock struct{}

// Now returns the current time.
func (SystemClock) Now() time.Time { return time.Now() }

// Sleep waits for d or until ctx ends.
func (SystemClock) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
