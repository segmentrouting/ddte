// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package policy is the registry's side of the basic policy: it loads the
// operator's policy file, reloads it when it changes, and streams it to every
// TE agent with WatchPolicy. The file's parser and the decisions made from it
// are in internal/policy, which the agent embeds.
package policy

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	basepolicy "github.com/segmentrouting/ddte/internal/policy"
)

// Defaults for Options.
const (
	// DefaultPoll is how often the file is checked for a change.
	DefaultPoll = 10 * time.Second
	// DefaultSendTimeout is how long one message to a watcher may take before
	// the watcher is dropped. It reconnects and gets the whole policy.
	DefaultSendTimeout = 30 * time.Second
)

// Options configures a Service.
type Options struct {
	// Dev is dev mode: static token hashes are kept and sent to agents.
	// Outside it they are dropped when the file is read, so they are never
	// distributed and never used.
	Dev bool
	// Poll is how often the file is checked. Zero means DefaultPoll.
	Poll time.Duration
	// SendTimeout bounds one message to a watcher. Zero means DefaultSendTimeout.
	SendTimeout time.Duration
}

type held struct {
	pol  *basepolicy.Policy
	msg  *registrypb.Policy
	hash [sha256.Size]byte
}

// Service holds the policy the registry serves. Current is what the registry
// authenticates callers with, and WatchPolicy streams the same policy.
type Service struct {
	registrypb.UnimplementedPolicyServiceServer
	path string
	opts Options
	log  *slog.Logger

	cur     atomic.Pointer[held]
	reloadM sync.Mutex // one reload at a time
	// rejected is the hash of the last file that was refused, so a bad file
	// that stays on disk is reported once, not on every poll.
	rejected    [sha256.Size]byte
	hasRejected bool
	trigger     chan struct{}
	hub         *hub
	metrics     counters
}

// Load reads the policy file for the first time. A file that is missing,
// does not parse or has no version stops the registry: it must not start with
// no policy and open its methods to nobody or to everybody.
func Load(path string, opts Options, log *slog.Logger) (*Service, error) {
	if opts.Poll <= 0 {
		opts.Poll = DefaultPoll
	}
	if opts.SendTimeout <= 0 {
		opts.SendTimeout = DefaultSendTimeout
	}
	s := &Service{path: path, opts: opts, log: log, trigger: make(chan struct{}, 1), hub: newHub()}
	h, err := s.read()
	if err != nil {
		return nil, fmt.Errorf("policy file %s: %w", path, err)
	}
	if h.pol.Version() < 1 {
		return nil, fmt.Errorf("policy file %s: version must be at least 1", path)
	}
	s.hasRejected = false
	s.cur.Store(h)
	s.metrics.version.Store(h.pol.Version())
	s.metrics.loads.Add(1)
	log.Info("policy loaded", "version", h.pol.Version(), "principals", len(h.msg.GetPrincipals()))
	return s, nil
}

// Current is the policy being served. It never changes under a caller: a
// reload replaces it whole.
func (s *Service) Current() *basepolicy.Policy { return s.cur.Load().pol }

// Dev reports whether static tokens are in use.
func (s *Service) Dev() bool { return s.opts.Dev }

func (s *Service) read() (*held, error) {
	b, err := os.ReadFile(s.path)
	if err != nil {
		return nil, err
	}
	pol, err := basepolicy.ParsePolicy(b)
	if err != nil {
		return nil, err
	}
	msg := pol.Proto(s.opts.Dev)
	if !s.opts.Dev {
		// Static tokens are dev mode only; drop them here so they are neither
		// used nor sent.
		if pol, err = basepolicy.FromProto(msg); err != nil {
			return nil, err
		}
	}
	return &held{pol: pol, msg: msg, hash: sha256.Sum256(b)}, nil
}

// Reload reads the file again. A file that is unchanged, by content, does
// nothing. A changed file that does not parse, or whose version is not higher
// than the one served, is rejected: the error is returned and the last good
// policy keeps being served. Watchers are told only after the new policy is in
// place.
func (s *Service) Reload() error {
	s.reloadM.Lock()
	defer s.reloadM.Unlock()
	b, err := os.ReadFile(s.path)
	if err != nil {
		return s.reject(nil, fmt.Errorf("read: %w", err))
	}
	old := s.cur.Load()
	sum := sha256.Sum256(b)
	if sum == old.hash {
		s.hasRejected = false
		return nil
	}
	if s.hasRejected && sum == s.rejected {
		return nil // already reported
	}
	h, err := s.read()
	if err != nil {
		return s.reject(&sum, err)
	}
	if h.pol.Version() <= old.pol.Version() {
		return s.reject(&sum, fmt.Errorf("version %d is not higher than the version served, %d", h.pol.Version(), old.pol.Version()))
	}
	s.hasRejected = false
	s.cur.Store(h)
	s.metrics.version.Store(h.pol.Version())
	s.metrics.loads.Add(1)
	s.log.Info("policy reloaded", "version", h.pol.Version(), "principals", len(h.msg.GetPrincipals()))
	s.hub.changed()
	return nil
}

// reject logs and counts a refused file and remembers its hash (sum, nil for a
// file that could not be read, which is retried and reported each time).
func (s *Service) reject(sum *[sha256.Size]byte, err error) error {
	if sum != nil {
		s.rejected, s.hasRejected = *sum, true
	}
	s.metrics.rejected.Add(1)
	// The error names a field or a version, never the file's contents.
	s.log.Warn("policy file rejected; the last good policy is still served", "error", err.Error(), "version", s.Current().Version())
	return err
}

// Trigger asks Run to reload now, for a SIGHUP. It never blocks.
func (s *Service) Trigger() {
	select {
	case s.trigger <- struct{}{}:
	default:
	}
}

// Run polls the file until ctx ends, and ends every WatchPolicy stream then.
func (s *Service) Run(ctx context.Context) error {
	defer s.hub.close()
	t := time.NewTicker(s.opts.Poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		case <-s.trigger:
		}
		_ = s.Reload() // logged and counted; the last good policy stays
	}
}
