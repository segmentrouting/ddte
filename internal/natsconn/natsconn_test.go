// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package natsconn

import "testing"

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		s       Settings
		wantErr bool
	}{
		{"loopback without TLS", Settings{URL: "nats://127.0.0.1:4222"}, false},
		{"localhost without TLS", Settings{URL: "nats://localhost:4222"}, false},
		{"remote without TLS", Settings{URL: "nats://nats.example.net:4222"}, true},
		{"remote with CA", Settings{URL: "tls://nats.example.net:4222", CA: "ca.pem"}, false},
		{"cert without key", Settings{URL: "nats://127.0.0.1:4222", Cert: "c.pem"}, true},
		{"key without cert", Settings{URL: "nats://127.0.0.1:4222", Key: "k.pem"}, true},
		{"cert and key", Settings{URL: "tls://nats.example.net:4222", Cert: "c.pem", Key: "k.pem"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.s.Validate()
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}
