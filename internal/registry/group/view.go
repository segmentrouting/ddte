// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package group

import (
	"context"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/caller"
	"github.com/segmentrouting/ddte/internal/registry/store"
)

// View is the operator's view of association groups: RegistryViewService's
// ListAssociationGroups. ListReservations is the bandwidth registry's and is
// not served yet.
type View struct {
	registrypb.UnimplementedRegistryViewServiceServer
	pool *pgxpool.Pool
	opts Options
}

// NewView returns the operator view over st.
func NewView(st *store.Store, opts Options) *View {
	return &View{pool: st.Pool(), opts: opts.withDefaults()}
}

// ListAssociationGroups lists groups in key order, optionally for one tenant,
// a page at a time. A designation whose lease has passed is listed until the
// sweep deletes it, and its expires_at shows that it has expired.
func (v *View) ListAssociationGroups(ctx context.Context, req *registrypb.ListAssociationGroupsRequest) (*registrypb.ListAssociationGroupsResponse, error) {
	var tenant *string
	if req.Tenant != nil {
		if req.GetTenant() == "" {
			return nil, caller.Invalid("tenant, when set, must not be empty")
		}
		t := req.GetTenant()
		tenant = &t
	}
	after, err := parseToken(req.GetPageToken())
	if err != nil {
		return nil, err
	}
	size := int(req.GetPageSize())
	if size <= 0 {
		size = v.opts.BatchSize
	}
	if size > MaxPageSize {
		size = MaxPageSize
	}

	var afterTenant *string
	var afterType int16
	var afterID string
	if after != nil {
		afterTenant, afterType, afterID = &after.tenant, int16(after.typ), after.id
	}
	rs, err := v.pool.Query(ctx, `
		SELECT tenant, type, id, designated_agent, designated_at, expires_at
		FROM association_groups
		WHERE ($1::text IS NULL OR tenant = $1)
		  AND ($2::text IS NULL OR (tenant, type, id) > ($2::text, $3::smallint, $4::text))
		ORDER BY tenant, type, id LIMIT $5`,
		tenant, afterTenant, afterType, afterID, size+1)
	if err != nil {
		return nil, fmt.Errorf("list association groups: %w", err)
	}
	defer rs.Close()
	resp := &registrypb.ListAssociationGroupsResponse{}
	var last key
	for rs.Next() {
		var g registrypb.AssociationGroup
		var k key
		var typ int16
		var designated, expires time.Time
		if err := rs.Scan(&k.tenant, &typ, &k.id, &g.DesignatedAgentAddress, &designated, &expires); err != nil {
			return nil, fmt.Errorf("list association groups: %w", err)
		}
		k.typ = commonpb.AssociationType(typ)
		if len(resp.Groups) == size {
			resp.NextPageToken = makeToken(last)
			break
		}
		g.Key = &registrypb.AssociationKey{Tenant: k.tenant, Type: k.typ, Id: k.id}
		g.DesignatedAt, g.ExpiresAt = timestamppb.New(designated), timestamppb.New(expires)
		resp.Groups = append(resp.Groups, &g)
		last = k
	}
	if err := rs.Err(); err != nil {
		return nil, fmt.Errorf("list association groups: %w", err)
	}
	return resp, nil
}

// makeToken is an opaque page token: the key of the last group returned.
func makeToken(k key) string {
	return base64.RawURLEncoding.EncodeToString([]byte(k.tenant + "\x00" + strconv.Itoa(int(k.typ)) + "\x00" + k.id))
}

func parseToken(tok string) (*key, error) {
	if tok == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	parts := strings.SplitN(string(raw), "\x00", 3)
	if err != nil || len(parts) != 3 {
		return nil, caller.Invalid("page_token is not valid")
	}
	typ, err := strconv.Atoi(parts[1])
	if err != nil {
		return nil, caller.Invalid("page_token is not valid")
	}
	return &key{tenant: parts[0], typ: commonpb.AssociationType(typ), id: parts[2]}, nil
}
