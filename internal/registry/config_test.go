// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package registry

import (
	"io"
	"strings"
	"testing"
	"time"
)

// env answers from m, with a policy file unless m sets the key itself.
func env(m map[string]string) func(string) string {
	return func(k string) string {
		if v, ok := m[k]; ok {
			return v
		}
		if k == "DDTE_REGISTRY_POLICY_FILE" {
			return "policy.yaml"
		}
		return ""
	}
}

func file(content string) func(string) ([]byte, error) {
	return func(string) ([]byte, error) { return []byte(content), nil }
}

// withDefaults fills in the durations a Config has when nothing sets them.
func withDefaults(c Config) Config {
	if c.SweepInterval == 0 {
		c.SweepInterval = 10 * time.Second
	}
	if c.EventRetention == 0 {
		c.EventRetention = 24 * time.Hour
	}
	if c.CapacityHoldDown == 0 {
		c.CapacityHoldDown = 5 * time.Minute
	}
	if c.PolicyPoll == 0 {
		c.PolicyPoll = 10 * time.Second
	}
	if c.PolicyFile == "" {
		c.PolicyFile = "policy.yaml"
	}
	if c.DesignationLease == 0 {
		c.DesignationLease = 30 * time.Second
	}
	return c
}

func TestParseConfig(t *testing.T) {
	const dsn = "postgres://u@127.0.0.1/db"
	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		file    string
		want    Config
		wantErr string
	}{
		{name: "flags only", args: []string{"-dev", "-postgres-dsn", dsn},
			want: withDefaults(Config{Listen: "127.0.0.1:8445", Dev: true, PostgresDSN: dsn})},
		{name: "environment", env: map[string]string{"DDTE_REGISTRY_DEV": "true", "DDTE_REGISTRY_POSTGRES_DSN": dsn},
			want: withDefaults(Config{Listen: "127.0.0.1:8445", Dev: true, PostgresDSN: dsn})},
		{name: "flag beats environment beats file",
			args: []string{"-config", "c.yaml", "-postgres-schema", "flag"},
			env:  map[string]string{"DDTE_REGISTRY_POSTGRES_SCHEMA": "env", "DDTE_REGISTRY_LISTEN": "127.0.0.1:9000"},
			file: "dev: true\npostgres-dsn: " + dsn + "\npostgres-schema: file\nlisten: 127.0.0.1:1\n",
			want: withDefaults(Config{Listen: "127.0.0.1:9000", Dev: true, PostgresDSN: dsn, PostgresSchema: "flag"})},
		{name: "bare -dev does not swallow the next flag", args: []string{"-dev", "-listen", "[::1]:9"},
			file: "postgres-dsn: " + dsn + "\n", env: map[string]string{"DDTE_REGISTRY_CONFIG": "c.yaml"},
			want: withDefaults(Config{Listen: "[::1]:9", Dev: true, PostgresDSN: dsn})},
		{name: "not dev mode and no TLS", args: []string{"-postgres-dsn", dsn}, wantErr: "mTLS only"},
		{name: "not dev mode with TLS", args: []string{"-postgres-dsn", dsn, "-tls-cert", "c", "-tls-key", "k", "-tls-client-ca", "ca", "-listen", "0.0.0.0:8445"},
			want: withDefaults(Config{Listen: "0.0.0.0:8445", PostgresDSN: dsn, TLSCert: "c", TLSKey: "k", TLSClientCA: "ca"})},
		{name: "partial TLS files", args: []string{"-dev", "-postgres-dsn", dsn, "-tls-cert", "c"}, wantErr: "go together"},
		{name: "dev with TLS may listen beyond loopback", args: []string{"-dev", "-postgres-dsn", dsn, "-tls-cert", "c", "-tls-key", "k", "-tls-client-ca", "ca", "-listen", "10.0.0.1:8445"},
			want: withDefaults(Config{Listen: "10.0.0.1:8445", Dev: true, PostgresDSN: dsn, TLSCert: "c", TLSKey: "k", TLSClientCA: "ca"})},
		{name: "no policy file", args: []string{"-dev", "-postgres-dsn", dsn}, env: map[string]string{"DDTE_REGISTRY_POLICY_FILE": ""}, wantErr: "policy-file"},
		{name: "a zero policy poll is refused", args: []string{"-dev", "-postgres-dsn", dsn, "-policy-poll", "0s"}, wantErr: "policy-poll must be positive"},
		{name: "no database", args: []string{"-dev"}, wantErr: "postgres-dsn"},
		{name: "non-loopback refused", args: []string{"-dev", "-postgres-dsn", dsn, "-listen", "0.0.0.0:8444"}, wantErr: "not loopback"},
		{name: "empty host means all interfaces and is refused", args: []string{"-dev", "-postgres-dsn", dsn, "-listen", ":8444"}, wantErr: "not loopback"},
		{name: "non-loopback allowed explicitly", args: []string{"-dev", "-postgres-dsn", dsn, "-listen", "10.0.0.1:8444", "-allow-non-loopback"},
			want: withDefaults(Config{Listen: "10.0.0.1:8444", Dev: true, PostgresDSN: dsn, AllowNonLoopback: true})},
		{name: "localhost is loopback", args: []string{"-dev", "-postgres-dsn", dsn, "-listen", "localhost:8444"},
			want: withDefaults(Config{Listen: "localhost:8444", Dev: true, PostgresDSN: dsn})},
		{name: "listen without a port", args: []string{"-dev", "-postgres-dsn", dsn, "-listen", "127.0.0.1"}, wantErr: "listen"},
		{name: "durations from a file, the environment and a flag",
			args: []string{"-config", "c.yaml", "-capacity-hold-down", "90s"},
			env:  map[string]string{"DDTE_REGISTRY_EVENT_RETENTION": "48h"},
			file: "dev: true\npostgres-dsn: " + dsn + "\nsweep-interval: 2s\ncapacity-hold-down: 1m\ndesignation-lease: 45s\n",
			want: Config{Listen: "127.0.0.1:8445", Dev: true, PostgresDSN: dsn, PolicyFile: "policy.yaml", PolicyPoll: 10 * time.Second,
				SweepInterval: 2 * time.Second, EventRetention: 48 * time.Hour, CapacityHoldDown: 90 * time.Second,
				DesignationLease: 45 * time.Second}},
		{name: "a zero designation lease is refused", args: []string{"-dev", "-postgres-dsn", dsn, "-designation-lease", "0s"}, wantErr: "designation-lease must be positive"},
		{name: "a zero hold-down is refused", args: []string{"-dev", "-postgres-dsn", dsn, "-capacity-hold-down", "0s"}, wantErr: "capacity-hold-down must be positive"},
		{name: "a negative sweep interval is refused", args: []string{"-dev", "-postgres-dsn", dsn, "-sweep-interval", "-1s"}, wantErr: "sweep-interval must be positive"},
		{name: "a duration that does not parse", args: []string{"-dev", "-postgres-dsn", dsn, "-event-retention", "soon"}, wantErr: "event-retention"},
		{name: "a platform needs its token in the environment", args: []string{"-dev", "-postgres-dsn", dsn, "-platform", "p:8443"}, wantErr: "DDTE_REGISTRY_PLATFORM_TOKEN"},
		{name: "a platform with its token", args: []string{"-dev", "-postgres-dsn", dsn, "-platform", "p:8443"},
			env:  map[string]string{"DDTE_REGISTRY_PLATFORM_TOKEN": "t"},
			want: withDefaults(Config{Listen: "127.0.0.1:8445", Dev: true, PostgresDSN: dsn, Platform: "p:8443", PlatformToken: "t"})},
		{name: "unknown config file key", args: []string{"-config", "c.yaml"}, file: "dev: true\nbogus: 1\n", wantErr: "bogus"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseConfig(tc.args, env(tc.env), file(tc.file), io.Discard)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("config = %+v, want %+v", got, tc.want)
			}
		})
	}
}
