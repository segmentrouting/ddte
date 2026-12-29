// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package registry

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/segmentrouting/ddte/internal/devauth"
	basepolicy "github.com/segmentrouting/ddte/internal/policy"
)

// The identities the tests use. The URI names follow the dev certificates.
const (
	agentURI    = "spiffe://ddte.dev/te-agent/a"
	opsURI      = "spiffe://ddte.dev/operator/ops"
	endpointURI = "spiffe://ddte.dev/endpoint/h"
)

// policyText is a policy file at a version: an agent, an operator and a host
// that is neither, each with a token (dev mode) and a certificate identity.
func policyText(version string) string {
	h := basepolicy.HashToken
	return "version: " + version + "\nprincipals:\n" +
		"- {id: agent-a, tenant: platform, tier: operator_managed, agent: true, token_sha256: " + h(agentToken) + ", certificates: [{san_uri: '" + agentURI + "'}]}\n" +
		"- {id: ops, tenant: platform, tier: operator_managed, operator: true, token_sha256: " + h(opsToken) + ", certificates: [{san_uri: '" + opsURI + "'}]}\n" +
		"- {id: host-h, tenant: acme, tier: operator_managed, token_sha256: " + h(hostToken) + ", certificates: [{san_uri: '" + endpointURI + "'}]}\n"
}

func writePolicy(t *testing.T, version string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(path, []byte(policyText(version)), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// devConfig is a dev-mode registry on a plaintext loopback listener.
func devConfig(t *testing.T) Config {
	t.Helper()
	return Config{Dev: true, PostgresDSN: dsn(t), PostgresSchema: schemaName(t), PolicyFile: writePolicy(t, "1"), PolicyPoll: 20 * time.Millisecond}
}

// dialDev connects to a dev-mode registry and presents a static token.
func dialDev(lis net.Listener, token string) (*grpc.ClientConn, error) {
	return grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(devauth.Token(token)))
}
