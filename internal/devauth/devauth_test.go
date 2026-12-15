// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package devauth

import "testing"

func TestToken(t *testing.T) {
	c := Token("dummy")
	md, err := c.GetRequestMetadata(t.Context())
	if err != nil || md["authorization"] != "Bearer dummy" {
		t.Errorf("%v, %v", md, err)
	}
	if c.RequireTransportSecurity() {
		t.Error("dev mode must work without TLS")
	}
}
