// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package templates

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/caller"
	"github.com/segmentrouting/ddte/internal/registry/store"
	"github.com/segmentrouting/ddte/pkg/constraints"
)

// Postgres' SQLSTATEs for a row that names one that does not exist
// (foreignKeyViolation), and for a delete of one that is named (restrictViolation).
const (
	foreignKeyViolation = "23503"
	restrictViolation   = "23001"
)

// Service is the intent template service: templates, the color map and
// WatchTemplates. Who may call it is decided by the registry's interceptor
// (package 6); until then writes are open in dev mode.
type Service struct {
	registrypb.UnimplementedIntentTemplateServiceServer
	pool    *pgxpool.Pool
	now     func() time.Time
	log     *slog.Logger
	opts    Options
	hub     *hub
	metrics *Metrics
}

// New returns a Service over st.
func New(st *store.Store, log *slog.Logger, opts Options) *Service {
	return &Service{pool: st.Pool(), now: st.Now, log: log, opts: opts.withDefaults(), hub: newHub(), metrics: &Metrics{}}
}

// Metrics returns the service's counters.
func (s *Service) Metrics() *Metrics { return s.metrics }

// Run ends every WatchTemplates stream cleanly when ctx ends. The streams work
// only while it runs, so the registry runs it beside its gRPC server.
func (s *Service) Run(ctx context.Context) error {
	<-ctx.Done()
	s.hub.close()
	return nil
}

func notFound(msg string) error {
	return caller.Failure(codes.NotFound, commonpb.Reason_REASON_INVALID_REQUEST, msg)
}

// attributeDefinitions returns the operator attributes a template may name, and
// why there are none if that is so: no platform, or one that did not answer.
func (s *Service) attributeDefinitions(ctx context.Context) (defs []*operatorpb.AttributeDefinition, why string) {
	if s.opts.Attributes == nil {
		return nil, "operator attributes need a platform, and this registry has none configured"
	}
	ctx, cancel := context.WithTimeout(ctx, s.opts.AttributeTimeout)
	defer cancel()
	defs, err := s.opts.Attributes.Attributes(ctx)
	if err != nil {
		s.log.Warn("could not read the platform's attribute registry; templates that name an attribute are refused", "error", err)
		return nil, "the platform's attribute registry could not be read, so attribute names cannot be checked"
	}
	return defs, ""
}

// CreateIntentTemplate compiles the template against the built-in fields and
// the platform's attributes, if there is a platform, and stores it. Warnings
// are returned in the response and logged.
func (s *Service) CreateIntentTemplate(ctx context.Context, req *registrypb.CreateIntentTemplateRequest) (*registrypb.CreateIntentTemplateResponse, error) {
	p := req.GetIntentTemplate()
	if err := validateShape(p); err != nil {
		return nil, err
	}
	defs, why := s.attributeDefinitions(ctx)
	env, err := constraints.NewEnv(defs)
	if err != nil {
		return nil, fmt.Errorf("build the constraint environment: %w", err)
	}
	warns, err := env.CheckIntentTemplate(p)
	if err != nil {
		msg := fmt.Sprintf("invalid expression: %v", err)
		if why != "" && mentionsAttributes(p) {
			msg += "; " + why
		}
		return nil, caller.Invalid(msg)
	}
	for _, w := range warns {
		s.log.Warn("intent template warning", "intent_template", p.GetName(), "warning", w)
	}
	b, err := proto.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("encode the intent template: %w", err)
	}
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO intent_templates (name, template, updated_at) VALUES ($1, $2, $3)
		ON CONFLICT (name) DO NOTHING`, p.GetName(), b, s.now())
	if err != nil {
		return nil, fmt.Errorf("store the intent template: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, caller.Failure(codes.AlreadyExists, commonpb.Reason_REASON_INVALID_REQUEST,
			fmt.Sprintf("intent template %q already exists", p.GetName()))
	}
	s.hub.changed()
	s.metrics.add(func(m *Snapshot) { m.TemplatesSet++ })
	s.log.Info("intent template created", "intent_template", p.GetName())
	return &registrypb.CreateIntentTemplateResponse{IntentTemplate: p, Warnings: warns}, nil
}

func mentionsAttributes(p *registrypb.IntentTemplate) bool {
	return strings.Contains(p.GetNodeFilter()+p.GetLinkFilter()+p.GetCost(), "attributes")
}

// GetIntentTemplate returns one intent template.
func (s *Service) GetIntentTemplate(ctx context.Context, req *registrypb.GetIntentTemplateRequest) (*registrypb.GetIntentTemplateResponse, error) {
	var b []byte
	err := s.pool.QueryRow(ctx, `SELECT template FROM intent_templates WHERE name = $1`, req.GetName()).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound(fmt.Sprintf("intent template %q not found", req.GetName()))
	}
	if err != nil {
		return nil, fmt.Errorf("read the intent template: %w", err)
	}
	p := &registrypb.IntentTemplate{}
	if err := proto.Unmarshal(b, p); err != nil {
		return nil, fmt.Errorf("decode the intent template: %w", err)
	}
	return &registrypb.GetIntentTemplateResponse{IntentTemplate: p}, nil
}

// ListIntentTemplates returns all intent templates ordered by name.
func (s *Service) ListIntentTemplates(ctx context.Context, _ *registrypb.ListIntentTemplatesRequest) (*registrypb.ListIntentTemplatesResponse, error) {
	ts, err := readTemplates(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	return &registrypb.ListIntentTemplatesResponse{IntentTemplates: ts}, nil
}

// DeleteIntentTemplate removes a template that no color uses. One a color
// uses is refused, naming the colors.
func (s *Service) DeleteIntentTemplate(ctx context.Context, req *registrypb.DeleteIntentTemplateRequest) (*registrypb.DeleteIntentTemplateResponse, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM intent_templates WHERE name = $1`, req.GetName())
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == restrictViolation || pgErr.Code == foreignKeyViolation) {
		return nil, s.inUse(ctx, req.GetName())
	}
	if err != nil {
		return nil, fmt.Errorf("delete the intent template: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, notFound(fmt.Sprintf("intent template %q not found", req.GetName()))
	}
	s.hub.changed()
	s.metrics.add(func(m *Snapshot) { m.TemplatesDeleted++ })
	s.log.Info("intent template deleted", "intent_template", req.GetName())
	return &registrypb.DeleteIntentTemplateResponse{}, nil
}

// inUse is the error for deleting a template that colors use.
func (s *Service) inUse(ctx context.Context, name string) error {
	rs, err := s.pool.Query(ctx, `SELECT color FROM color_entries WHERE template_name = $1 ORDER BY color`, name)
	var colors []string
	if err == nil {
		defer rs.Close()
		for rs.Next() {
			var c int64
			if rs.Scan(&c) == nil {
				colors = append(colors, strconv.FormatInt(c, 10))
			}
		}
	}
	return caller.Failure(codes.FailedPrecondition, commonpb.Reason_REASON_INVALID_REQUEST,
		fmt.Sprintf("intent template %q is used by color %s; delete or change the color first", name, strings.Join(colors, ", ")))
}

// SetColor maps a color to an existing template, creating or replacing the
// entry.
func (s *Service) SetColor(ctx context.Context, req *registrypb.SetColorRequest) (*registrypb.SetColorResponse, error) {
	e := req.GetEntry()
	if err := validateColor(e); err != nil {
		return nil, err
	}
	b, err := proto.Marshal(e)
	if err != nil {
		return nil, fmt.Errorf("encode the color entry: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO color_entries (color, template_name, entry, updated_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (color) DO UPDATE SET template_name = EXCLUDED.template_name,
			entry = EXCLUDED.entry, updated_at = EXCLUDED.updated_at`,
		int64(e.GetColor()), e.GetTemplateName(), b, s.now())
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == foreignKeyViolation {
		return nil, caller.Invalid(fmt.Sprintf("intent template %q does not exist", e.GetTemplateName()))
	}
	if err != nil {
		return nil, fmt.Errorf("store the color entry: %w", err)
	}
	s.hub.changed()
	s.metrics.add(func(m *Snapshot) { m.ColorsSet++ })
	s.log.Info("color set", "color", e.GetColor(), "intent_template", e.GetTemplateName())
	return &registrypb.SetColorResponse{Entry: e}, nil
}

// GetColor returns one color entry.
func (s *Service) GetColor(ctx context.Context, req *registrypb.GetColorRequest) (*registrypb.GetColorResponse, error) {
	var b []byte
	err := s.pool.QueryRow(ctx, `SELECT entry FROM color_entries WHERE color = $1`, int64(req.GetColor())).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound(fmt.Sprintf("color %d not found", req.GetColor()))
	}
	if err != nil {
		return nil, fmt.Errorf("read the color entry: %w", err)
	}
	e := &registrypb.ColorEntry{}
	if err := proto.Unmarshal(b, e); err != nil {
		return nil, fmt.Errorf("decode the color entry: %w", err)
	}
	return &registrypb.GetColorResponse{Entry: e}, nil
}

// ListColors returns every color entry ordered by color.
func (s *Service) ListColors(ctx context.Context, _ *registrypb.ListColorsRequest) (*registrypb.ListColorsResponse, error) {
	cs, err := readColors(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	return &registrypb.ListColorsResponse{Entries: cs}, nil
}

// DeleteColor removes a color entry.
func (s *Service) DeleteColor(ctx context.Context, req *registrypb.DeleteColorRequest) (*registrypb.DeleteColorResponse, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM color_entries WHERE color = $1`, int64(req.GetColor()))
	if err != nil {
		return nil, fmt.Errorf("delete the color entry: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, notFound(fmt.Sprintf("color %d not found", req.GetColor()))
	}
	s.hub.changed()
	s.metrics.add(func(m *Snapshot) { m.ColorsDeleted++ })
	s.log.Info("color deleted", "color", req.GetColor())
	return &registrypb.DeleteColorResponse{}, nil
}

type queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func readTemplates(ctx context.Context, q queryer) ([]*registrypb.IntentTemplate, error) {
	rs, err := q.Query(ctx, `SELECT template FROM intent_templates ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list the intent templates: %w", err)
	}
	defer rs.Close()
	var out []*registrypb.IntentTemplate
	for rs.Next() {
		var b []byte
		if err := rs.Scan(&b); err != nil {
			return nil, err
		}
		p := &registrypb.IntentTemplate{}
		if err := proto.Unmarshal(b, p); err != nil {
			return nil, fmt.Errorf("decode an intent template: %w", err)
		}
		out = append(out, p)
	}
	return out, rs.Err()
}

func readColors(ctx context.Context, q queryer) ([]*registrypb.ColorEntry, error) {
	rs, err := q.Query(ctx, `SELECT entry FROM color_entries ORDER BY color`)
	if err != nil {
		return nil, fmt.Errorf("list the color entries: %w", err)
	}
	defer rs.Close()
	var out []*registrypb.ColorEntry
	for rs.Next() {
		var b []byte
		if err := rs.Scan(&b); err != nil {
			return nil, err
		}
		e := &registrypb.ColorEntry{}
		if err := proto.Unmarshal(b, e); err != nil {
			return nil, fmt.Errorf("decode a color entry: %w", err)
		}
		out = append(out, e)
	}
	return out, rs.Err()
}
