// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
)

// Defaults for the reconnect backoff.
const (
	defaultMinBackoff = time.Second
	defaultMaxBackoff = 30 * time.Second
)

// TemplateSync keeps the agent's intent templates and color map in step with
// ddte-registry's WatchTemplates. It reconnects with backoff, keeps the last
// set it received, and writes that set to disk so an agent that restarts while
// the registry is down serves from it. The registry is the authority: the first
// message of every stream replaces what the agent holds, and within a stream a
// message older than the last one received is ignored.
type TemplateSync struct {
	Client registrypb.IntentTemplateServiceClient
	// Path is the file the last set is kept in. Empty keeps no copy.
	Path string
	// Apply installs a set; Service.SetTemplates has this shape. Its error (a
	// template that does not compile) is logged, and the rest still apply.
	Apply func([]*registrypb.IntentTemplate, []*registrypb.ColorEntry) error
	Log   *slog.Logger
	// MinBackoff and MaxBackoff bound the wait between reconnects (default 1 s
	// and 30 s). The wait doubles after a stream that delivered nothing.
	MinBackoff, MaxBackoff time.Duration
	// Sleep waits d or until ctx ends. Nil uses a timer; tests replace it.
	Sleep func(ctx context.Context, d time.Duration) error

	once  sync.Once
	ready chan struct{}

	mu   sync.Mutex
	held *registrypb.WatchTemplatesResponse
}

// Ready is closed once a set has been applied, from the registry or from disk.
func (t *TemplateSync) Ready() <-chan struct{} {
	t.once.Do(func() { t.ready = make(chan struct{}) })
	return t.ready
}

// Held is the last set received, or nil.
func (t *TemplateSync) Held() *registrypb.WatchTemplatesResponse {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.held
}

func (t *TemplateSync) log() *slog.Logger {
	if t.Log == nil {
		return slog.Default()
	}
	return t.Log
}

// Run loads the saved set, then watches the registry until ctx ends.
func (t *TemplateSync) Run(ctx context.Context) error {
	t.LoadSaved()
	minB, maxB := t.MinBackoff, t.MaxBackoff
	if minB <= 0 {
		minB = defaultMinBackoff
	}
	if maxB < minB {
		maxB = max(defaultMaxBackoff, minB)
	}
	backoff := minB
	for {
		got, err := t.watchOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if got {
			backoff = minB
		}
		t.log().Warn("the registry's template stream ended; reconnecting", "error", err, "in", backoff.String())
		if err := t.sleep(ctx, backoff); err != nil {
			return err
		}
		backoff = min(backoff*2, maxB)
	}
}

func (t *TemplateSync) sleep(ctx context.Context, d time.Duration) error {
	if t.Sleep != nil {
		return t.Sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// watchOnce runs one stream. It reports whether any message arrived.
func (t *TemplateSync) watchOnce(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := t.Client.WatchTemplates(ctx, &registrypb.WatchTemplatesRequest{})
	if err != nil {
		return false, err
	}
	got := false
	var last uint64
	for {
		m, err := stream.Recv()
		if err != nil {
			return got, err
		}
		if got && m.GetVersion() < last {
			t.log().Warn("ignored a template set older than the last one received", "version", m.GetVersion(), "held", last)
			continue
		}
		got, last = true, m.GetVersion()
		t.receive(m)
	}
}

// receive applies a set from the registry and keeps it.
func (t *TemplateSync) receive(m *registrypb.WatchTemplatesResponse) {
	t.mu.Lock()
	same := t.held != nil && sameSet(t.held, m)
	t.held = m
	t.mu.Unlock()
	if same {
		return
	}
	// Kept before it is applied, so what the agent serves from is always on disk.
	if err := t.save(m); err != nil {
		t.log().Warn("could not save the template set; a restart while the registry is down will have none", "error", err)
	}
	t.apply(m)
}

func (t *TemplateSync) apply(m *registrypb.WatchTemplatesResponse) {
	if err := t.Apply(m.GetIntentTemplates(), m.GetColors()); err != nil {
		t.log().Warn("some intent templates were not applied", "error", err)
	}
	select {
	case <-t.Ready():
	default:
		close(t.ready)
	}
}

// sameSet reports whether two messages hold the same templates and colors,
// whatever their versions.
func sameSet(a, b *registrypb.WatchTemplatesResponse) bool {
	x := &registrypb.WatchTemplatesResponse{IntentTemplates: a.GetIntentTemplates(), Colors: a.GetColors()}
	y := &registrypb.WatchTemplatesResponse{IntentTemplates: b.GetIntentTemplates(), Colors: b.GetColors()}
	return proto.Equal(x, y)
}

// LoadSaved applies the set kept on disk, if there is one, so the agent can
// serve before the registry answers. A file that cannot be read or decoded is
// logged and ignored.
func (t *TemplateSync) LoadSaved() {
	if t.Path == "" {
		return
	}
	b, err := os.ReadFile(t.Path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	m := &registrypb.WatchTemplatesResponse{}
	if err == nil {
		err = proto.Unmarshal(b, m)
	}
	if err != nil {
		t.log().Warn("could not read the saved template set; waiting for the registry", "path", t.Path, "error", err)
		return
	}
	t.mu.Lock()
	t.held = m
	t.mu.Unlock()
	t.log().Info("serving the saved template set until the registry answers",
		"intent_templates", len(m.GetIntentTemplates()), "colors", len(m.GetColors()))
	t.apply(m)
}

// save writes the set to Path by writing a temporary file in the same
// directory and renaming it, so a crash leaves the old set or the new one.
func (t *TemplateSync) save(m *registrypb.WatchTemplatesResponse) error {
	if t.Path == "" {
		return nil
	}
	b, err := proto.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}
	dir := filepath.Dir(t.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".templates-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_, werr := f.Write(b)
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(name)
		return werr
	}
	if err := os.Rename(name, t.Path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
