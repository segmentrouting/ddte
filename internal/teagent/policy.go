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
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/policy"
)

// PolicySource is where the agent reads the basic policy it decides with. The
// answer is nil until a policy is held, and every decision then fails closed.
type PolicySource interface {
	Current() *policy.Policy
}

// PolicyStatus describes the policy an agent holds, for readiness and metrics.
type PolicyStatus struct {
	Held    bool
	Version uint64
	// Age is how long ago the held policy was received (from disk: loaded).
	Age time.Duration
	// Older is the version the registry serves when it is lower than the one
	// held, else zero.
	Older uint64
}

// Detail is the status in words, for the readiness detail.
func (s PolicyStatus) Detail() string {
	if !s.Held {
		return "no policy held"
	}
	d := fmt.Sprintf("policy version %d, held %s", s.Version, s.Age.Round(time.Second))
	if s.Older != 0 {
		d += fmt.Sprintf("; registry serves policy version %d, older than held %d", s.Older, s.Version)
	}
	return d
}

type heldPolicy struct {
	pol *policy.Policy
	at  time.Time
}

// PolicySync keeps the agent's copy of the basic policy in step with
// ddte-registry's WatchPolicy, modeled on TemplateSync. The agent decides from
// its copy, so a registry outage changes nothing it can do. A policy is applied
// only if its version is higher than the one held; a lower one is kept out,
// logged once per version, counted and shown in the status. There is no maximum
// age: how stale a copy may get is an open question, and the version and age
// are exported so an operator can watch it.
type PolicySync struct {
	Client registrypb.PolicyServiceClient
	// Path is the file the policy is kept in. Empty keeps no copy.
	Path string
	// Dev is true in dev mode, the only mode in which static token hashes are
	// honored. Outside it they are dropped from every policy received.
	Dev bool
	Log *slog.Logger
	// MinBackoff and MaxBackoff bound the wait between reconnects.
	MinBackoff, MaxBackoff time.Duration
	// Sleep waits d or until ctx ends. Nil uses a timer; tests replace it.
	Sleep func(ctx context.Context, d time.Duration) error
	// Now is the clock; nil uses time.Now.
	Now func() time.Time

	once  sync.Once
	ready chan struct{}

	held atomic.Pointer[heldPolicy]

	mu         sync.Mutex
	olderLog   uint64 // the version already logged
	older      atomic.Uint64
	lowerCount atomic.Uint64
	badCount   atomic.Uint64
}

// Ready is closed once a policy is held, from the registry or from disk.
func (p *PolicySync) Ready() <-chan struct{} {
	p.once.Do(func() { p.ready = make(chan struct{}) })
	return p.ready
}

// Current implements PolicySource.
func (p *PolicySync) Current() *policy.Policy {
	if h := p.held.Load(); h != nil {
		return h.pol
	}
	return nil
}

// Rejected counts the policies kept out because their version was lower than
// the one held, and those that failed to parse.
func (p *PolicySync) Rejected() (lower, invalid uint64) {
	return p.lowerCount.Load(), p.badCount.Load()
}

func (p *PolicySync) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *PolicySync) log() *slog.Logger {
	if p.Log == nil {
		return slog.Default()
	}
	return p.Log
}

// Status reports what is held.
func (p *PolicySync) Status() PolicyStatus {
	h := p.held.Load()
	if h == nil {
		return PolicyStatus{}
	}
	st := PolicyStatus{Held: true, Version: h.pol.Version(), Age: p.now().Sub(h.at)}
	if o := p.older.Load(); o != 0 && o < st.Version {
		st.Older = o
	}
	return st
}

// Run loads the saved policy, then watches the registry until ctx ends.
func (p *PolicySync) Run(ctx context.Context) error {
	p.LoadSaved()
	minB, maxB := p.MinBackoff, p.MaxBackoff
	if minB <= 0 {
		minB = defaultMinBackoff
	}
	if maxB < minB {
		maxB = max(defaultMaxBackoff, minB)
	}
	backoff := minB
	for {
		got, err := p.watchOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if got {
			backoff = minB
		}
		p.log().Warn("the registry's policy stream ended; reconnecting", "error", err, "in", backoff.String())
		if err := p.sleep(ctx, backoff); err != nil {
			return err
		}
		backoff = min(backoff*2, maxB)
	}
}

func (p *PolicySync) sleep(ctx context.Context, d time.Duration) error {
	if p.Sleep != nil {
		return p.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// watchOnce runs one stream. It reports whether any message arrived.
func (p *PolicySync) watchOnce(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := p.Client.WatchPolicy(ctx, &registrypb.WatchPolicyRequest{})
	if err != nil {
		return false, err
	}
	got := false
	for {
		m, err := stream.Recv()
		if err != nil {
			return got, err
		}
		got = true
		p.receive(m.GetPolicy())
	}
}

// receive applies a policy from the registry if it is newer than the one held.
func (p *PolicySync) receive(m *registrypb.Policy) {
	pol, err := policy.FromProto(m)
	if err != nil {
		p.badCount.Add(1)
		// The policy itself is never logged.
		p.log().Error("the registry sent a policy that does not validate; keeping the one held", "version", m.GetVersion(), "error", err)
		return
	}
	if !p.Dev {
		if pol, err = pol.WithoutTokens(); err != nil {
			p.badCount.Add(1)
			p.log().Error("could not apply the registry's policy; keeping the one held", "version", m.GetVersion(), "error", err)
			return
		}
	}
	if cur := p.held.Load(); cur != nil {
		switch v := pol.Version(); {
		case v == cur.pol.Version():
			p.older.Store(0)
			return
		case v < cur.pol.Version():
			p.reject(v, cur.pol.Version())
			return
		}
	}
	p.older.Store(0)
	// Kept before it is applied, so what the agent decides from is on disk.
	if err := p.save(pol); err != nil {
		p.log().Warn("could not save the policy; a restart while the registry is down will have none", "error", err)
	}
	p.install(pol, p.now())
}

// reject records a lower version from the registry. It logs once per version.
func (p *PolicySync) reject(got, held uint64) {
	p.lowerCount.Add(1)
	p.older.Store(got)
	p.mu.Lock()
	first := p.olderLog != got
	p.olderLog = got
	p.mu.Unlock()
	if first {
		p.log().Error("registry serves a policy older than the one held; keeping the held copy",
			"registry_version", got, "held_version", held)
	}
}

func (p *PolicySync) install(pol *policy.Policy, at time.Time) {
	p.held.Store(&heldPolicy{pol: pol, at: at})
	p.log().Info("policy applied", "version", pol.Version())
	select {
	case <-p.Ready():
	default:
		close(p.ready)
	}
}

// LoadSaved applies the policy kept on disk, if there is one, so the agent can
// decide before the registry answers. A copy with permissions wider than 0600,
// or one that cannot be read or parsed, is logged and ignored.
func (p *PolicySync) LoadSaved() {
	if p.Path == "" {
		return
	}
	fi, err := os.Stat(p.Path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		p.log().Warn("could not read the saved policy; waiting for the registry", "path", p.Path, "error", err)
		return
	}
	if fi.Mode().Perm()&0o077 != 0 {
		p.log().Warn("ignoring the saved policy: its permissions are wider than 0600; waiting for the registry",
			"path", p.Path, "mode", fi.Mode().Perm().String())
		return
	}
	b, err := os.ReadFile(p.Path)
	m := &registrypb.Policy{}
	if err == nil {
		err = proto.Unmarshal(b, m)
	}
	var pol *policy.Policy
	if err == nil {
		pol, err = policy.FromProto(m)
	}
	if err == nil && !p.Dev {
		pol, err = pol.WithoutTokens()
	}
	if err != nil {
		p.badCount.Add(1)
		p.log().Warn("ignoring the saved policy: it does not parse; waiting for the registry", "path", p.Path, "error", err)
		return
	}
	p.log().Info("deciding from the saved policy until the registry answers", "version", pol.Version())
	p.install(pol, p.now())
}

// save writes the policy by writing a temporary file in the same directory,
// with mode 0600, and renaming it, so a crash leaves the old copy or the new.
func (p *PolicySync) save(pol *policy.Policy) error {
	if p.Path == "" {
		return nil
	}
	b, err := proto.Marshal(pol.Proto(p.Dev))
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}
	dir := filepath.Dir(p.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".policy-*") // CreateTemp makes the file 0600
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
	if err := os.Rename(name, p.Path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
