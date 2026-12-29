// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package templates

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/store"
)

const dsnEnv = "DDTE_TEST_POSTGRES_DSN"

// guard bounds every wait on the registry's goroutines; a passing test never
// waits for it.
const guard = 20 * time.Second

var schemaCounter atomic.Int64

// fakePlatform is the platform's attribute registry, which a test can take down.
type fakePlatform struct {
	mu   sync.Mutex
	defs []*operatorpb.AttributeDefinition
	down bool
}

func (f *fakePlatform) Attributes(context.Context) ([]*operatorpb.AttributeDefinition, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errors.New("platform unreachable")
	}
	return f.defs, nil
}

func (f *fakePlatform) setDown(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = v
}

func countryAttr() *operatorpb.AttributeDefinition {
	return &operatorpb.AttributeDefinition{
		Name: "country_codes", Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING,
		AppliesTo:       []operatorpb.ElementKind{operatorpb.ElementKind_ELEMENT_KIND_LINK},
		FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_CLOSED,
		DefaultTtl:      durationpb.New(24 * time.Hour),
	}
}

type env struct {
	t   *testing.T
	svc *Service
	ctx context.Context
}

func newEnv(t *testing.T, attrs AttributeSource) *env {
	t.Helper()
	dsn := os.Getenv(dsnEnv)
	if dsn == "" {
		t.Fatalf("set %s to run the registry integration tests", dsnEnv)
	}
	schema := fmt.Sprintf("tpl_%d_%d", os.Getpid(), schemaCounter.Add(1))
	t.Cleanup(func() {
		conn, err := pgx.Connect(context.Background(), dsn)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close(context.Background()) }() // nothing to lose on close
		_, _ = conn.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
	})
	st, err := store.Open(context.Background(), store.Options{DSN: dsn, Schema: schema})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	svc := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Attributes: attrs})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = svc.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return &env{t: t, svc: svc, ctx: context.Background()}
}

func (e *env) create(p *registrypb.IntentTemplate) error {
	_, err := e.svc.CreateIntentTemplate(e.ctx, &registrypb.CreateIntentTemplateRequest{IntentTemplate: p})
	return err
}

func (e *env) mustCreate(name string) {
	e.t.Helper()
	if err := e.create(&registrypb.IntentTemplate{Name: name}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) setColor(c uint32, tpl string) error {
	_, err := e.svc.SetColor(e.ctx, &registrypb.SetColorRequest{Entry: &registrypb.ColorEntry{Color: c, TemplateName: tpl}})
	return err
}

func wantCode(t *testing.T, err error, want codes.Code) {
	t.Helper()
	if got := status.Code(err); got != want {
		t.Fatalf("code = %v (%v), want %v", got, err, want)
	}
}

func u32(v uint32) *uint32 { return &v }

func TestIntentTemplateLifecycle(t *testing.T) {
	e := newEnv(t, nil)
	p := &registrypb.IntentTemplate{Name: "low-delay", Cost: "link.delay_us"}
	if err := e.create(p); err != nil {
		t.Fatal(err)
	}
	g, err := e.svc.GetIntentTemplate(e.ctx, &registrypb.GetIntentTemplateRequest{Name: "low-delay"})
	if err != nil || g.GetIntentTemplate().GetCost() != "link.delay_us" {
		t.Fatalf("get = %v, %v", g, err)
	}
	e.mustCreate("another")
	l, _ := e.svc.ListIntentTemplates(e.ctx, &registrypb.ListIntentTemplatesRequest{})
	if len(l.GetIntentTemplates()) != 2 || l.GetIntentTemplates()[0].GetName() != "another" {
		t.Fatalf("list = %v", l.GetIntentTemplates())
	}
	wantCode(t, e.create(p), codes.AlreadyExists)
	if _, err := e.svc.DeleteIntentTemplate(e.ctx, &registrypb.DeleteIntentTemplateRequest{Name: "low-delay"}); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.GetIntentTemplate(e.ctx, &registrypb.GetIntentTemplateRequest{Name: "low-delay"})
	wantCode(t, err, codes.NotFound)
	_, err = e.svc.DeleteIntentTemplate(e.ctx, &registrypb.DeleteIntentTemplateRequest{Name: "low-delay"})
	wantCode(t, err, codes.NotFound)
	if got := e.svc.Metrics().Snapshot(); got.TemplatesSet != 2 || got.TemplatesDeleted != 1 {
		t.Errorf("metrics = %+v", got)
	}
}

func TestInvalidIntentTemplatesAreRefused(t *testing.T) {
	bad := map[string]*registrypb.IntentTemplate{
		"nil":                nil,
		"bad name":           {Name: "Has Space"},
		"empty name":         {},
		"filter not bool":    {Name: "p", NodeFilter: "node.asn"},
		"unknown field":      {Name: "p", LinkFilter: "link.no_such_field == 1"},
		"flex-algo too low":  {Name: "p", FlexAlgo: 5},
		"flex-algo too high": {Name: "p", FlexAlgo: 256},
		"unknown diversity":  {Name: "p", DefaultDiversity: 99},
		"empty waypoint":     {Name: "p", WaypointNodeKeys: []string{"a", " "}},
		"repeated waypoint":  {Name: "p", WaypointNodeKeys: []string{"a", "a"}},
		"huge expression":    {Name: "p", LinkFilter: strings.Repeat("true && ", MaxExprLen) + "true"},
	}
	e := newEnv(t, nil)
	for name, p := range bad {
		t.Run(name, func(t *testing.T) { wantCode(t, e.create(p), codes.InvalidArgument) })
	}
	if err := e.create(&registrypb.IntentTemplate{Name: "ok", FlexAlgo: 128, WaypointNodeKeys: []string{"n1", "n2"}}); err != nil {
		t.Errorf("flex-algo and waypoints: %v", err)
	}
}

func TestWithNoPlatformAnAttributeTemplateIsRefused(t *testing.T) {
	e := newEnv(t, nil)
	err := e.create(&registrypb.IntentTemplate{Name: "eu", LinkFilter: "link.attributes.country_codes == 'BEL'"})
	wantCode(t, err, codes.InvalidArgument)
	if !strings.Contains(err.Error(), "no platform") && !strings.Contains(err.Error(), "none configured") {
		t.Errorf("the error does not say why: %v", err)
	}
	// Built-in fields only: accepted.
	if err := e.create(&registrypb.IntentTemplate{Name: "fast", LinkFilter: "link.delay_us < 5000u", Cost: "link.delay_us"}); err != nil {
		t.Errorf("a built-in-only template was refused: %v", err)
	}
}

func TestWithAPlatformAttributeNamesAreChecked(t *testing.T) {
	plat := &fakePlatform{defs: []*operatorpb.AttributeDefinition{countryAttr()}}
	e := newEnv(t, plat)
	if err := e.create(&registrypb.IntentTemplate{Name: "eu", LinkFilter: "link.attributes.country_codes == 'BEL'"}); err != nil {
		t.Fatalf("a registered attribute was refused: %v", err)
	}
	wantCode(t, e.create(&registrypb.IntentTemplate{Name: "typo", LinkFilter: "link.attributes.country_code == 'BEL'"}), codes.InvalidArgument)
	wantCode(t, e.create(&registrypb.IntentTemplate{Name: "type", LinkFilter: "link.attributes.country_codes == 3"}), codes.InvalidArgument)

	// With the platform down, a template naming an attribute is refused and
	// says why; a built-in-only template is still accepted.
	plat.setDown(true)
	err := e.create(&registrypb.IntentTemplate{Name: "eu2", LinkFilter: "link.attributes.country_codes == 'BEL'"})
	wantCode(t, err, codes.InvalidArgument)
	if !strings.Contains(err.Error(), "could not be read") {
		t.Errorf("the error does not say the platform was unreachable: %v", err)
	}
	if err := e.create(&registrypb.IntentTemplate{Name: "plain", Cost: "link.delay_us"}); err != nil {
		t.Errorf("a built-in-only template was refused with the platform down: %v", err)
	}
	// And it recovers with the platform.
	plat.setDown(false)
	if err := e.create(&registrypb.IntentTemplate{Name: "eu2", LinkFilter: "link.attributes.country_codes == 'BEL'"}); err != nil {
		t.Errorf("after the platform came back: %v", err)
	}
}

func TestFailOpenAttributeWarns(t *testing.T) {
	carbon := countryAttr()
	carbon.Name, carbon.Type = "carbon", operatorpb.AttributeType_ATTRIBUTE_TYPE_DOUBLE
	carbon.FreshnessPolicy = operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_OPEN
	e := newEnv(t, &fakePlatform{defs: []*operatorpb.AttributeDefinition{carbon}})
	r, err := e.svc.CreateIntentTemplate(e.ctx, &registrypb.CreateIntentTemplateRequest{
		IntentTemplate: &registrypb.IntentTemplate{Name: "green", Cost: "link.attributes.carbon"}})
	if err != nil || len(r.GetWarnings()) != 1 || !strings.Contains(r.GetWarnings()[0], "carbon") {
		t.Fatalf("resp = %v, err = %v", r, err)
	}
	r, err = e.svc.CreateIntentTemplate(e.ctx, &registrypb.CreateIntentTemplateRequest{
		IntentTemplate: &registrypb.IntentTemplate{Name: "green-guarded", Cost: "has(link.attributes.carbon) ? link.attributes.carbon : 0.0"}})
	if err != nil || len(r.GetWarnings()) != 0 {
		t.Fatalf("resp = %v, err = %v", r, err)
	}
}

func TestStoredTemplateIsNotAliasedToTheCallersMessage(t *testing.T) {
	e := newEnv(t, nil)
	p := &registrypb.IntentTemplate{Name: "p", Description: "before"}
	if err := e.create(p); err != nil {
		t.Fatal(err)
	}
	p.Description = "after"
	g, _ := e.svc.GetIntentTemplate(e.ctx, &registrypb.GetIntentTemplateRequest{Name: "p"})
	if g.GetIntentTemplate().GetDescription() != "before" {
		t.Fatalf("description = %q", g.GetIntentTemplate().GetDescription())
	}
}

func TestColors(t *testing.T) {
	e := newEnv(t, nil)
	e.mustCreate("low-delay")
	e.mustCreate("cheap")

	// The rules: non-zero, an existing template, valid defaults.
	wantCode(t, e.setColor(0, "low-delay"), codes.InvalidArgument)
	wantCode(t, e.setColor(100, "no-such-template"), codes.InvalidArgument)
	wantCode(t, e.setColor(100, ""), codes.InvalidArgument)
	for name, entry := range map[string]*registrypb.ColorEntry{
		"setup priority 8":         {Color: 1, TemplateName: "cheap", DefaultReservationSetupPriority: u32(8)},
		"hold priority 8":          {Color: 1, TemplateName: "cheap", DefaultReservationHoldPriority: u32(8)},
		"hold weaker than setup":   {Color: 1, TemplateName: "cheap", DefaultReservationSetupPriority: u32(2), DefaultReservationHoldPriority: u32(5)},
		"zero bandwidth":           {Color: 1, TemplateName: "cheap", DefaultBandwidthBps: new(uint64)},
		"association type unknown": {Color: 1, TemplateName: "cheap", DefaultAssociationType: 99},
	} {
		_, err := e.svc.SetColor(e.ctx, &registrypb.SetColorRequest{Entry: entry})
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v, want InvalidArgument", name, err)
		}
	}
	_, err := e.svc.SetColor(e.ctx, &registrypb.SetColorRequest{})
	wantCode(t, err, codes.InvalidArgument)

	// Create, read, replace.
	bw := uint64(1_000_000)
	entry := &registrypb.ColorEntry{Color: 100, TemplateName: "low-delay", DefaultReservationSetupPriority: u32(3), DefaultReservationHoldPriority: u32(3),
		DefaultBandwidthBps: &bw, DefaultAssociationType: commonpb.AssociationType_ASSOCIATION_TYPE_DISJOINT}
	if _, err := e.svc.SetColor(e.ctx, &registrypb.SetColorRequest{Entry: entry}); err != nil {
		t.Fatal(err)
	}
	g, err := e.svc.GetColor(e.ctx, &registrypb.GetColorRequest{Color: 100})
	if err != nil || g.GetEntry().GetTemplateName() != "low-delay" || g.GetEntry().GetDefaultBandwidthBps() != bw ||
		g.GetEntry().GetDefaultReservationSetupPriority() != 3 {
		t.Fatalf("GetColor = %v, %v", g, err)
	}
	if err := e.setColor(100, "cheap"); err != nil {
		t.Fatal(err)
	}
	g, _ = e.svc.GetColor(e.ctx, &registrypb.GetColorRequest{Color: 100})
	if g.GetEntry().GetTemplateName() != "cheap" || g.GetEntry().DefaultBandwidthBps != nil {
		t.Errorf("the entry was not replaced whole: %v", g.GetEntry())
	}
	if err := e.setColor(4294967295, "cheap"); err != nil {
		t.Errorf("the largest color: %v", err)
	}
	if err := e.setColor(7, "low-delay"); err != nil {
		t.Fatal(err)
	}
	l, _ := e.svc.ListColors(e.ctx, &registrypb.ListColorsRequest{})
	if len(l.GetEntries()) != 3 || l.GetEntries()[0].GetColor() != 7 || l.GetEntries()[2].GetColor() != 4294967295 {
		t.Errorf("ListColors = %v", l.GetEntries())
	}
	_, err = e.svc.GetColor(e.ctx, &registrypb.GetColorRequest{Color: 5})
	wantCode(t, err, codes.NotFound)
}

func TestATemplateAColorUsesCannotBeDeleted(t *testing.T) {
	e := newEnv(t, nil)
	e.mustCreate("low-delay")
	for _, c := range []uint32{200, 100} {
		if err := e.setColor(c, "low-delay"); err != nil {
			t.Fatal(err)
		}
	}
	_, err := e.svc.DeleteIntentTemplate(e.ctx, &registrypb.DeleteIntentTemplateRequest{Name: "low-delay"})
	wantCode(t, err, codes.FailedPrecondition)
	if !strings.Contains(err.Error(), "100, 200") {
		t.Errorf("the error does not name the colors: %v", err)
	}
	if _, err := e.svc.GetIntentTemplate(e.ctx, &registrypb.GetIntentTemplateRequest{Name: "low-delay"}); err != nil {
		t.Errorf("the template was deleted anyway: %v", err)
	}
	for _, c := range []uint32{100, 200} {
		if _, err := e.svc.DeleteColor(e.ctx, &registrypb.DeleteColorRequest{Color: c}); err != nil {
			t.Fatal(err)
		}
	}
	_, err = e.svc.DeleteColor(e.ctx, &registrypb.DeleteColorRequest{Color: 100})
	wantCode(t, err, codes.NotFound)
	if _, err := e.svc.DeleteIntentTemplate(e.ctx, &registrypb.DeleteIntentTemplateRequest{Name: "low-delay"}); err != nil {
		t.Errorf("deleting an unused template: %v", err)
	}
}

// watchStream is a WatchTemplates server stream the test reads.
type watchStream struct {
	grpc.ServerStream
	ctx context.Context
	out chan *registrypb.WatchTemplatesResponse
}

func (s *watchStream) Context() context.Context { return s.ctx }
func (s *watchStream) Send(m *registrypb.WatchTemplatesResponse) error {
	s.out <- m
	return nil
}

type watcher struct {
	t    *testing.T
	st   *watchStream
	done chan error
}

func (e *env) watch() *watcher {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	st := &watchStream{ctx: ctx, out: make(chan *registrypb.WatchTemplatesResponse, 1024)}
	w := &watcher{t: e.t, st: st, done: make(chan error, 1)}
	go func() { w.done <- e.svc.WatchTemplates(&registrypb.WatchTemplatesRequest{}, st) }()
	e.t.Cleanup(cancel)
	return w
}

func (w *watcher) next() *registrypb.WatchTemplatesResponse {
	w.t.Helper()
	select {
	case m := <-w.st.out:
		return m
	case err := <-w.done:
		w.t.Fatalf("stream ended (%v)", err)
	case <-time.After(guard):
		w.t.Fatal("no message")
	}
	return nil
}

func names(m *registrypb.WatchTemplatesResponse) string {
	var ts []string
	for _, p := range m.GetIntentTemplates() {
		ts = append(ts, p.GetName())
	}
	var cs []string
	for _, c := range m.GetColors() {
		cs = append(cs, fmt.Sprintf("%d=%s", c.GetColor(), c.GetTemplateName()))
	}
	return fmt.Sprintf("%v %v", ts, cs)
}

func TestWatcherGetsTheFullSetFirstThenEveryChange(t *testing.T) {
	e := newEnv(t, nil)
	e.mustCreate("a")
	if err := e.setColor(1, "a"); err != nil {
		t.Fatal(err)
	}
	w := e.watch()
	first := w.next()
	if names(first) != "[a] [1=a]" || first.GetVersion() == 0 {
		t.Fatalf("first message = %s, version %d; want the full set", names(first), first.GetVersion())
	}
	last := first.GetVersion()
	steps := []struct {
		do   func() error
		want string
	}{
		{func() error { return e.create(&registrypb.IntentTemplate{Name: "b"}) }, "[a b] [1=a]"},
		{func() error { return e.setColor(2, "b") }, "[a b] [1=a 2=b]"},
		{func() error { return e.setColor(1, "b") }, "[a b] [1=b 2=b]"},
		{func() error { _, err := e.svc.DeleteColor(e.ctx, &registrypb.DeleteColorRequest{Color: 2}); return err }, "[a b] [1=b]"},
		{func() error {
			_, err := e.svc.DeleteIntentTemplate(e.ctx, &registrypb.DeleteIntentTemplateRequest{Name: "a"})
			return err
		}, "[b] [1=b]"},
	}
	for i, s := range steps {
		if err := s.do(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		m := w.next()
		if names(m) != s.want {
			t.Errorf("step %d: set = %s, want %s", i, names(m), s.want)
		}
		if m.GetVersion() <= last {
			t.Errorf("step %d: version %d after %d", i, m.GetVersion(), last)
		}
		last = m.GetVersion()
	}
}

func TestARefusedChangeSendsNothing(t *testing.T) {
	e := newEnv(t, nil)
	e.mustCreate("a")
	w := e.watch()
	w.next()
	// Each of these fails, so nothing is committed and no one is told.
	wantCode(t, e.create(&registrypb.IntentTemplate{Name: "a"}), codes.AlreadyExists)
	wantCode(t, e.create(&registrypb.IntentTemplate{Name: "BAD"}), codes.InvalidArgument)
	wantCode(t, e.setColor(0, "a"), codes.InvalidArgument)
	wantCode(t, e.setColor(5, "missing"), codes.InvalidArgument)
	if err := e.setColor(6, "a"); err != nil {
		t.Fatal(err)
	}
	// The first thing the watcher hears is the real change.
	if m := w.next(); names(m) != "[a] [6=a]" {
		t.Errorf("set = %s; a refused change was sent or the real one lost", names(m))
	}
	select {
	case m := <-w.st.out:
		t.Errorf("an extra message: %s", names(m))
	default:
	}
}

func TestEveryWatcherSeesTheChangeAndALateOneTheFullSet(t *testing.T) {
	e := newEnv(t, nil)
	w1, w2 := e.watch(), e.watch()
	w1.next()
	w2.next()
	e.mustCreate("a")
	for i, w := range []*watcher{w1, w2} {
		if m := w.next(); names(m) != "[a] []" {
			t.Errorf("watcher %d: %s", i, names(m))
		}
	}
	w3 := e.watch()
	if m := w3.next(); names(m) != "[a] []" {
		t.Errorf("a late watcher's first message = %s, want the full set", names(m))
	}
	if got := e.svc.Metrics().Snapshot().Watchers; got != 3 {
		t.Errorf("watchers = %d, want 3", got)
	}
}

func TestShutdownEndsWatchersCleanly(t *testing.T) {
	e := newEnv(t, nil)
	w := e.watch()
	w.next()
	e.svc.hub.close() // what Run does when its context ends
	select {
	case err := <-w.done:
		if err != nil {
			t.Errorf("the stream ended with %v, want a clean end", err)
		}
	case <-time.After(guard):
		t.Fatal("the stream did not end")
	}
	late := e.watch()
	select {
	case err := <-late.done:
		wantCode(t, err, codes.Unavailable)
	case <-time.After(guard):
		t.Fatal("a stream opened after shutdown did not end")
	}
}
