// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
)

// fakeRegistry is a registry whose WatchTemplates a test scripts: it fails the
// first fail calls, then serves each call from the messages the test sends.
type fakeRegistry struct {
	registrypb.UnimplementedIntentTemplateServiceServer
	mu    sync.Mutex
	calls int
	fail  int
	msgs  chan *registrypb.WatchTemplatesResponse
}

func newFakeRegistry() *fakeRegistry {
	return &fakeRegistry{msgs: make(chan *registrypb.WatchTemplatesResponse, 16)}
}

func (f *fakeRegistry) WatchTemplates(_ *registrypb.WatchTemplatesRequest, s registrypb.IntentTemplateService_WatchTemplatesServer) error {
	f.mu.Lock()
	f.calls++
	failing := f.calls <= f.fail
	f.mu.Unlock()
	if failing {
		return status.Error(codes.Unavailable, "registry is down")
	}
	for {
		select {
		case m := <-f.msgs:
			if m == nil { // the test ends this stream
				return nil
			}
			if err := s.Send(m); err != nil {
				return err
			}
		case <-s.Context().Done():
			return s.Context().Err()
		}
	}
}

func set(version uint64, names ...string) *registrypb.WatchTemplatesResponse {
	m := &registrypb.WatchTemplatesResponse{Version: version}
	for _, n := range names {
		m.IntentTemplates = append(m.IntentTemplates, &registrypb.IntentTemplate{Name: n})
	}
	return m
}

// applied records what the agent was given.
type applied struct {
	mu   sync.Mutex
	sets [][]string
	ch   chan struct{}
}

func newApplied() *applied { return &applied{ch: make(chan struct{}, 64)} }

func (a *applied) apply(ts []*registrypb.IntentTemplate, _ []*registrypb.ColorEntry) error {
	var names []string
	for _, p := range ts {
		names = append(names, p.GetName())
	}
	a.mu.Lock()
	a.sets = append(a.sets, names)
	a.mu.Unlock()
	a.ch <- struct{}{}
	return nil
}

// wait returns once n sets have been applied.
func (a *applied) wait(t *testing.T, n int) [][]string {
	t.Helper()
	for {
		a.mu.Lock()
		got := len(a.sets)
		sets := append([][]string(nil), a.sets...)
		a.mu.Unlock()
		if got >= n {
			return sets
		}
		select {
		case <-a.ch:
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for %d applied sets, have %d", n, got)
		}
	}
}

type run struct {
	cancel context.CancelFunc
	done   chan error
}

func start(t *testing.T, ts *TemplateSync) *run {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	r := &run{cancel: cancel, done: make(chan error, 1)}
	go func() { r.done <- ts.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-r.done; err != nil {
			t.Log(err)
		}
	})
	return r
}

func (r *run) stop(t *testing.T) {
	t.Helper()
	r.cancel()
	if err := <-r.done; !errors.Is(err, context.Canceled) {
		t.Errorf("Run returned %v", err)
	}
	r.done <- nil // for the cleanup
}

func TestTemplateSyncAppliesSavesAndFollowsChanges(t *testing.T) {
	reg := newFakeRegistry()
	conn := serve(t, func(s *grpc.Server) { registrypb.RegisterIntentTemplateServiceServer(s, reg) })
	path := filepath.Join(t.TempDir(), "sub", "templates.pb")
	ap := newApplied()
	ts := &TemplateSync{Client: registrypb.NewIntentTemplateServiceClient(conn), Path: path, Apply: ap.apply, Log: quiet}
	select {
	case <-ts.Ready():
		t.Fatal("ready before any set")
	default:
	}
	start(t, ts)
	reg.msgs <- set(5, "a")
	ap.wait(t, 1)
	<-ts.Ready()
	reg.msgs <- set(6, "a")      // the same content: not applied again
	reg.msgs <- set(7, "a", "b") // a change
	sets := ap.wait(t, 2)
	if len(sets) != 2 || len(sets[1]) != 2 {
		t.Fatalf("applied %v; want [a] then [a b], the repeat skipped", sets)
	}
	if h := ts.Held(); h.GetVersion() != 7 {
		t.Errorf("held version %d, want 7", h.GetVersion())
	}
	// The set on disk is the last one received.
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	saved := &registrypb.WatchTemplatesResponse{}
	if err := proto.Unmarshal(b, saved); err != nil || len(saved.GetIntentTemplates()) != 2 {
		t.Errorf("saved set = %v, %v", saved, err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("the saved set has mode %v, want 0600", fi.Mode().Perm())
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("%d files left in the state directory, want only the set", len(entries))
	}
}

func TestTemplateSyncReconnectsWithBackoff(t *testing.T) {
	reg := newFakeRegistry()
	reg.fail = 3
	conn := serve(t, func(s *grpc.Server) { registrypb.RegisterIntentTemplateServiceServer(s, reg) })
	ap := newApplied()
	var mu sync.Mutex
	var waits []time.Duration
	ts := &TemplateSync{
		Client: registrypb.NewIntentTemplateServiceClient(conn), Apply: ap.apply, Log: quiet,
		MinBackoff: time.Second, MaxBackoff: 5 * time.Second,
		// No wall-clock sleeping: record the wait and go on.
		Sleep: func(ctx context.Context, d time.Duration) error {
			mu.Lock()
			waits = append(waits, d)
			mu.Unlock()
			return ctx.Err()
		},
	}
	start(t, ts)
	reg.msgs <- set(1, "a")
	ap.wait(t, 1)
	// A stream that delivered something resets the backoff; then it ends.
	reg.msgs <- nil
	reg.msgs <- set(2, "a", "b")
	ap.wait(t, 2)
	mu.Lock()
	defer mu.Unlock()
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, time.Second}
	if len(waits) < len(want) {
		t.Fatalf("waits %v, want at least %v", waits, want)
	}
	for i, w := range want {
		if waits[i] != w {
			t.Errorf("wait %d = %v, want %v (all %v)", i, waits[i], w, waits)
		}
	}
}

func TestTemplateSyncBackoffIsCapped(t *testing.T) {
	reg := newFakeRegistry()
	reg.fail = 6
	conn := serve(t, func(s *grpc.Server) { registrypb.RegisterIntentTemplateServiceServer(s, reg) })
	ap := newApplied()
	var mu sync.Mutex
	var waits []time.Duration
	ts := &TemplateSync{
		Client: registrypb.NewIntentTemplateServiceClient(conn), Apply: ap.apply, Log: quiet,
		MinBackoff: time.Second, MaxBackoff: 4 * time.Second,
		Sleep: func(ctx context.Context, d time.Duration) error {
			mu.Lock()
			waits = append(waits, d)
			mu.Unlock()
			return ctx.Err()
		},
	}
	start(t, ts)
	reg.msgs <- set(1, "a")
	ap.wait(t, 1)
	mu.Lock()
	defer mu.Unlock()
	for i, w := range waits {
		if w > 4*time.Second {
			t.Errorf("wait %d = %v, over the cap", i, w)
		}
	}
	if len(waits) != 6 || waits[5] != 4*time.Second {
		t.Errorf("waits = %v, want six ending at the cap", waits)
	}
}

func TestTemplateSyncFirstMessageReplacesAndOlderOnAStreamIsIgnored(t *testing.T) {
	reg := newFakeRegistry()
	conn := serve(t, func(s *grpc.Server) { registrypb.RegisterIntentTemplateServiceServer(s, reg) })
	path := filepath.Join(t.TempDir(), "t.pb")
	// The agent already holds a later version, as after a registry restart that
	// reset its versions.
	b, _ := proto.Marshal(set(900, "saved"))
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	ap := newApplied()
	ts := &TemplateSync{Client: registrypb.NewIntentTemplateServiceClient(conn), Path: path, Apply: ap.apply, Log: quiet,
		Sleep: func(ctx context.Context, _ time.Duration) error { return ctx.Err() }}
	start(t, ts)
	reg.msgs <- set(1, "fresh") // first of the stream: replaces the saved set
	reg.msgs <- set(3, "fresh", "more")
	reg.msgs <- set(2, "stale") // older than the last on this stream: ignored
	reg.msgs <- set(4, "fresh", "more", "most")
	sets := ap.wait(t, 4)
	want := [][]string{{"saved"}, {"fresh"}, {"fresh", "more"}, {"fresh", "more", "most"}}
	if len(sets) != 4 {
		t.Fatalf("applied %v, want %v", sets, want)
	}
	for i := range want {
		if len(sets[i]) != len(want[i]) || sets[i][0] != want[i][0] {
			t.Errorf("applied[%d] = %v, want %v", i, sets[i], want[i])
		}
	}
}

func TestAnAgentRestartedWithTheRegistryDownServesFromItsSavedSet(t *testing.T) {
	reg := newFakeRegistry()
	conn := serve(t, func(s *grpc.Server) { registrypb.RegisterIntentTemplateServiceServer(s, reg) })
	path := filepath.Join(t.TempDir(), "t.pb")
	ap := newApplied()
	first := &TemplateSync{Client: registrypb.NewIntentTemplateServiceClient(conn), Path: path, Apply: ap.apply, Log: quiet}
	r := start(t, first)
	reg.msgs <- set(1, "plain", "narrow-only")
	ap.wait(t, 1)
	r.stop(t)

	// The agent restarts and the registry never answers: every call fails.
	down := newFakeRegistry()
	down.fail = 1 << 30
	conn2 := serve(t, func(s *grpc.Server) { registrypb.RegisterIntentTemplateServiceServer(s, down) })
	ap2 := newApplied()
	second := &TemplateSync{Client: registrypb.NewIntentTemplateServiceClient(conn2), Path: path, Apply: ap2.apply, Log: quiet,
		Sleep: func(ctx context.Context, _ time.Duration) error { <-ctx.Done(); return ctx.Err() }}
	start(t, second)
	sets := ap2.wait(t, 1)
	<-second.Ready()
	if len(sets[0]) != 2 {
		t.Errorf("served %v from the saved set, want both templates", sets[0])
	}
}

func TestTemplateSyncIgnoresAnUnreadableSavedSet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.pb")
	if err := os.WriteFile(path, []byte("not a protobuf \xff\xff"), 0o600); err != nil {
		t.Fatal(err)
	}
	ap := newApplied()
	ts := &TemplateSync{Path: path, Apply: ap.apply, Log: quiet}
	ts.LoadSaved()
	select {
	case <-ts.Ready():
		t.Error("ready from a file that is not a template set")
	default:
	}
	// A missing file is not an error either.
	(&TemplateSync{Path: filepath.Join(t.TempDir(), "none"), Apply: ap.apply, Log: quiet}).LoadSaved()
	if len(ap.sets) != 0 {
		t.Errorf("applied %v", ap.sets)
	}
}

func TestAnAgentWithNoPlatformLeavesOutAnAttributeTemplateAndRefusesIt(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	before := e.svc.TemplatesNotCompiled()
	// "ghost" is a name the test policy allows. It names an operator attribute,
	// which an agent with no platform cannot compile; "plain" still works.
	err := e.svc.SetTemplates([]*registrypb.IntentTemplate{
		{Name: "plain"},
		{Name: "ghost", LinkFilter: "link.attributes.country_codes == 'BEL'"},
	}, []*registrypb.ColorEntry{{Color: 100, TemplateName: "plain"}})
	if err == nil {
		t.Fatal("no error for a template that cannot compile")
	}
	if got := e.svc.TemplatesNotCompiled() - before; got != 1 {
		t.Errorf("templates not compiled = %d, want 1", got)
	}
	if len(e.svc.state.Load().colors) != 1 {
		t.Error("the color map was not kept")
	}
	cl := e.open(t, hostToken, hello(1))
	if r := cl.ask(t, pathReq("r1", toAddress(loopback(4)), "plain")); r.GetResult() == nil {
		t.Fatalf("the template that compiles was refused: %v", r.GetError())
	}
	got := cl.ask(t, pathReq("r2", toAddress(loopback(4)), "ghost")).GetError()
	if got == nil || got.GetReason() != commonpb.Reason_REASON_INVALID_REQUEST {
		t.Fatalf("error = %v, want REASON_INVALID_REQUEST", got)
	}
	if want := `intent template "ghost" cannot be used: it names an operator attribute, and this agent has no platform attribute registry`; got.GetMessage() != want {
		t.Errorf("message %q, want %q", got.GetMessage(), want)
	}
	// Once the registry stops sending it, a name is just unknown again.
	if err := e.svc.SetTemplates([]*registrypb.IntentTemplate{{Name: "plain"}}, nil); err != nil {
		t.Fatal(err)
	}
	if got := cl.ask(t, pathReq("r3", toAddress(loopback(4)), "ghost")).GetError(); got.GetMessage() != "unknown intent template" {
		t.Errorf("message %q", got.GetMessage())
	}
}

func TestAnAgentWithPlatformAttributesCompilesAnAttributeTemplate(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates(), cfg: Config{PlatformAttributes: true}})
	tpls := []*registrypb.IntentTemplate{{Name: "plain"}, {Name: "ghost", LinkFilter: "link.attributes.country_codes == 'BEL'"}}
	// Templates first, attributes later: the template is out until its attribute arrives.
	if err := e.svc.SetTemplates(tpls, nil); err == nil {
		t.Fatal("compiled before the attribute was known")
	}
	if err := e.svc.SetAttributes(nil); err == nil {
		t.Fatal("still compiled with no attributes")
	}
	if err := e.svc.SetAttributes(attrsForTest()); err != nil {
		t.Fatalf("the template did not compile once the attribute arrived: %v", err)
	}
	if _, ok := e.svc.state.Load().intentTemplates["ghost"]; !ok {
		t.Error("the attribute template is not in use")
	}
}
