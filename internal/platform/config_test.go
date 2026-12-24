// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package platform

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/segmentrouting/ddte/internal/topology/ingest"
	"github.com/segmentrouting/ddte/internal/topology/sources"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func file(content string) func(string) ([]byte, error) {
	return func(string) ([]byte, error) { return []byte(content), nil }
}

func TestParseConfig(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		file    string
		want    Config
		wantErr string
	}{
		{name: "flags only", args: []string{"-dev", "-policy-file", "p.yaml"},
			want: Config{Listen: "127.0.0.1:8443", Dev: true, PolicyFile: "p.yaml"}},
		{name: "environment", args: nil, env: map[string]string{"DDTE_PLATFORM_DEV": "true", "DDTE_PLATFORM_POLICY_FILE": "e.yaml"},
			want: Config{Listen: "127.0.0.1:8443", Dev: true, PolicyFile: "e.yaml"}},
		{name: "flag beats environment beats file",
			args: []string{"-config", "c.yaml", "-policy-file", "flag.yaml"},
			env:  map[string]string{"DDTE_PLATFORM_POLICY_FILE": "env.yaml", "DDTE_PLATFORM_LISTEN": "127.0.0.1:9000"},
			file: "dev: true\npolicy-file: file.yaml\nlisten: 127.0.0.1:1\n",
			want: Config{Listen: "127.0.0.1:9000", Dev: true, PolicyFile: "flag.yaml"}},
		{name: "bare -dev does not swallow the next flag", args: []string{"-dev", "-listen", "[::1]:9"},
			file: "policy-file: f.yaml\n", env: map[string]string{"DDTE_PLATFORM_CONFIG": "c.yaml"},
			want: Config{Listen: "[::1]:9", Dev: true, PolicyFile: "f.yaml"}},
		{name: "not dev mode", args: []string{"-policy-file", "p.yaml"}, wantErr: "only dev mode"},
		{name: "dev without policy file", args: []string{"-dev"}, wantErr: "policy-file"},
		{name: "non-loopback refused", args: []string{"-dev", "-policy-file", "p", "-listen", "0.0.0.0:8443"}, wantErr: "not loopback"},
		{name: "empty host means all interfaces and is refused", args: []string{"-dev", "-policy-file", "p", "-listen", ":8443"}, wantErr: "not loopback"},
		{name: "non-loopback allowed explicitly", args: []string{"-dev", "-policy-file", "p", "-listen", "10.0.0.1:8443", "-allow-non-loopback"},
			want: Config{Listen: "10.0.0.1:8443", Dev: true, PolicyFile: "p", AllowNonLoopback: true}},
		{name: "localhost is loopback", args: []string{"-dev", "-policy-file", "p", "-listen", "localhost:8443"},
			want: Config{Listen: "localhost:8443", Dev: true, PolicyFile: "p"}},
		{name: "unknown config file key", args: []string{"-config", "c.yaml"}, file: "dev: true\nbogus: 1\n", wantErr: "bogus"},
		{name: "topology from the environment, retention in a file",
			args: []string{"-dev", "-policy-file", "p", "-config", "c.yaml"}, file: "change-log-retention: 6h\nnats-url: nats://127.0.0.1:4222\n",
			env:  map[string]string{"DDTE_PLATFORM_POSTGRES_DSN": "postgres://u@127.0.0.1/db"},
			want: Config{Listen: "127.0.0.1:8443", Dev: true, PolicyFile: "p", PostgresDSN: "postgres://u@127.0.0.1/db", NATSURL: "nats://127.0.0.1:4222", ChangeLogRetention: 6 * time.Hour}},
		{name: "nats without postgres", args: []string{"-dev", "-policy-file", "p", "-nats-url", "nats://127.0.0.1:4222"}, wantErr: "needs postgres-dsn"},
		{name: "plaintext nats off loopback", args: []string{"-dev", "-policy-file", "p", "-postgres-dsn", "x", "-nats-url", "nats://nats.example.net:4222"}, wantErr: "no TLS"},
		{name: "bad retention", args: []string{"-dev", "-policy-file", "p", "-change-log-retention", "soon"}, wantErr: "invalid"},
		{name: "stream max age", args: []string{"-dev", "-policy-file", "p", "-nats-stream-max-age", "48h"}, want: Config{Dev: true, PolicyFile: "p", Listen: "127.0.0.1:8443", NATSStreamMaxAge: 48 * time.Hour}},
		{name: "zero stream max age", args: []string{"-dev", "-policy-file", "p", "-nats-stream-max-age", "0s"}, wantErr: "positive"},
		{name: "source timers", args: []string{"-dev", "-policy-file", "p", "-source-hold-down", "5s", "-source-sweep-window", "2m"}, want: Config{Dev: true, PolicyFile: "p", Listen: "127.0.0.1:8443", SourceHoldDown: 5 * time.Second, SourceSweepWindow: 2 * time.Minute}},
		{name: "zero source hold-down", args: []string{"-dev", "-policy-file", "p", "-source-hold-down", "0s"}, wantErr: "positive"},
		{name: "zero retention", args: []string{"-dev", "-policy-file", "p", "-change-log-retention", "0s"}, wantErr: "positive"},
		{name: "bad bool", args: []string{"-dev=maybe"}, wantErr: "invalid"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseConfig(tc.args, env(tc.env), file(tc.file), io.Discard)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := tc.want
			if want.NATSStream == "" {
				want.NATSStream = "goBMP"
			}
			if want.NATSStreamMaxAge == 0 {
				want.NATSStreamMaxAge = ingest.DefaultStreamMaxAge
			}
			if want.SourceHoldDown == 0 {
				want.SourceHoldDown = sources.DefaultHoldDown
			}
			if want.SourceSweepWindow == 0 {
				want.SourceSweepWindow = sources.DefaultSweepWindow
			}
			if want.ChangeLogRetention == 0 {
				want.ChangeLogRetention = 24 * time.Hour
			}
			if got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}
