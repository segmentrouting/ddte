// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package replay

import (
	"io"
	"strings"
	"testing"
)

func parse(t *testing.T, args []string, env map[string]string, files map[string]string) (Config, error) {
	t.Helper()
	getenv := func(k string) string { return env[k] }
	read := func(p string) ([]byte, error) {
		if b, ok := files[p]; ok {
			return []byte(b), nil
		}
		return nil, io.ErrUnexpectedEOF
	}
	return ParseConfig(args, getenv, read, io.Discard)
}

func TestConfigPrecedenceIsFlagThenEnvThenFile(t *testing.T) {
	files := map[string]string{"c.yaml": "rate: 1\nloops: 5\nrestamp: true\n"}
	env := map[string]string{"DSDN_REPLAY_RATE": "2", "DSDN_REPLAY_LOOPS": "6"}
	cfg, err := parse(t, []string{"-config", "c.yaml", "-rate", "3"}, env, files)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Rate != 3 || cfg.Loops != 6 || !cfg.Restamp {
		t.Fatalf("got rate=%v loops=%v restamp=%v; want 3 (flag), 6 (env), true (file)", cfg.Rate, cfg.Loops, cfg.Restamp)
	}
}

func TestConfigFileFromEnvironment(t *testing.T) {
	cfg, err := parse(t, nil, map[string]string{"DSDN_REPLAY_CONFIG": "c.yaml"}, map[string]string{"c.yaml": "loops: 9\n"})
	if err != nil || cfg.Loops != 9 {
		t.Fatalf("got %+v, %v", cfg, err)
	}
}

func TestConfigDefaults(t *testing.T) {
	cfg, err := parse(t, nil, nil, nil)
	if err != nil || cfg.Loops != 1 || cfg.Rate != 0 || cfg.NATSURL != "nats://127.0.0.1:4222" {
		t.Fatalf("got %+v, %v", cfg, err)
	}
}

func TestConfigRejects(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		env   map[string]string
		files map[string]string
		want  string
	}{
		{"bad flag value", []string{"-rate", "fast"}, nil, nil, "invalid syntax"},
		{"bad env value", nil, map[string]string{"DSDN_REPLAY_LOOPS": "x"}, nil, "DSDN_REPLAY_LOOPS"},
		{"unknown file key", []string{"-config", "c.yaml"}, nil, map[string]string{"c.yaml": "rte: 1\n"}, "rte"},
		{"negative rate", []string{"-rate", "-1"}, nil, nil, "negative"},
		{"plaintext off loopback", []string{"-nats-url", "nats://nats.example.net:4222"}, nil, nil, "no TLS"},
		{"cert without key", []string{"-tls-cert", "c.pem"}, nil, nil, "together"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parse(t, tc.args, tc.env, tc.files)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

func TestConfigAllowsTLSOffLoopbackAndPlaintextOnLoopback(t *testing.T) {
	for _, args := range [][]string{
		{"-nats-url", "tls://nats.example.net:4222"},
		{"-nats-url", "nats://nats.example.net:4222", "-tls-ca", "ca.pem"},
		{"-nats-url", "nats://localhost:4222"},
		{"-nats-url", "nats://[::1]:4222"},
	} {
		if _, err := parse(t, args, nil, nil); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestBareRestampFlagIsTrueAndDoesNotTakeTheNextArgument(t *testing.T) {
	cfg, err := parse(t, []string{"-restamp", "-rate", "7"}, nil, nil)
	if err != nil || !cfg.Restamp || cfg.Rate != 7 {
		t.Fatalf("got %+v, %v", cfg, err)
	}
	if cfg, err = parse(t, []string{"-restamp=false"}, map[string]string{"DSDN_REPLAY_RESTAMP": "true"}, nil); err != nil || cfg.Restamp {
		t.Fatalf("an explicit flag must beat the environment: %+v, %v", cfg, err)
	}
}
