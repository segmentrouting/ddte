// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package group

import (
	"fmt"
	"net"
	"strconv"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/caller"
)

// key is a validated association group key.
type key struct {
	tenant string
	typ    commonpb.AssociationType
	id     string
}

// validateKey checks a group key at the API boundary. The tenant comes from the
// asking agent, which verified it from the endpoint's identity.
func validateKey(k *registrypb.AssociationKey) (key, error) {
	if k == nil {
		return key{}, caller.Invalid("key is required")
	}
	switch k.GetType() {
	case commonpb.AssociationType_ASSOCIATION_TYPE_DISJOINT, commonpb.AssociationType_ASSOCIATION_TYPE_CO_ROUTED:
	default:
		return key{}, caller.Invalid("key.type must be DISJOINT or CO_ROUTED")
	}
	if err := text("key.tenant", k.GetTenant(), MaxTenantBytes); err != nil {
		return key{}, err
	}
	if err := text("key.id", k.GetId(), MaxGroupIDBytes); err != nil {
		return key{}, err
	}
	return key{tenant: k.GetTenant(), typ: k.GetType(), id: k.GetId()}, nil
}

func text(field, v string, limit int) error {
	if v == "" {
		return caller.Invalid(field + " must not be empty")
	}
	if len(v) > limit {
		return caller.Invalid(fmt.Sprintf("%s is longer than %d bytes", field, limit))
	}
	return nil
}

// validateAddress checks that addr is host:port with a non-empty host and a
// port from 1 to 65535: where other agents reach the designated agent.
func validateAddress(addr string) error {
	if err := text("agent_address", addr, MaxAddressBytes); err != nil {
		return err
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return caller.Invalid("agent_address must be host:port")
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return caller.Invalid("agent_address must be host:port with a port from 1 to 65535")
	}
	return nil
}
