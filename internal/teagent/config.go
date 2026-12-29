// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import "time"

// Config holds the agent's tunables. A zero field takes the default.
type Config struct {
	// LeaseDuration is how long a lease lasts without renewal (default 60 s).
	LeaseDuration time.Duration
	// RenewInterval is the renewal interval a lease advertises (default 20 s).
	// Clients add jitter, as the API asks.
	RenewInterval time.Duration
	// StaleTimeout is how long the leases of a dropped session are kept for a
	// reconnect with Replay (default 120 s).
	StaleTimeout time.Duration
	// HeartbeatInterval is advertised in Welcome (default 30 s).
	HeartbeatInterval time.Duration
	// ClassMaxAge bounds how long a cached path class is reused. A result can
	// change without a topology change because an attribute's freshness runs
	// out with time (default 30 s).
	ClassMaxAge time.Duration
	// SweepInterval is how often expired leases are removed (default 10 s).
	SweepInterval time.Duration
	// QueueSize bounds the responses queued for one session. A session that
	// does not read its stream is closed with UNAVAILABLE when it fills
	// (default 64).
	QueueSize int
	// RequestsPerSecond and Burst limit one session's, or one principal's
	// unary, requests (defaults 50 and 100).
	RequestsPerSecond float64
	Burst             int
	// MaxLeasesPerPrincipal bounds the paths one principal holds (default 10000).
	MaxLeasesPerPrincipal int
	// MaxReplay bounds the installed paths in one Replay (default 10000).
	MaxReplay int
	// MaxClasses bounds the class cache; when full it is emptied (default 100000).
	MaxClasses int
	// PlatformAttributes says the agent reads the platform's attribute
	// registry. Without it a template that names an operator attribute cannot
	// be compiled, and a request for one is refused with that reason.
	PlatformAttributes bool
	// DevMode lets a session that declares no source address use its peer
	// address, as the API allows for dev-mode servers.
	DevMode bool
	// Now is the clock (default time.Now). Tests inject a fixed one.
	Now func() time.Time
}

func (c Config) withDefaults() Config {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&c.LeaseDuration, 60*time.Second)
	def(&c.RenewInterval, 20*time.Second)
	def(&c.StaleTimeout, 120*time.Second)
	def(&c.HeartbeatInterval, 30*time.Second)
	def(&c.ClassMaxAge, 30*time.Second)
	def(&c.SweepInterval, 10*time.Second)
	if c.QueueSize <= 0 {
		c.QueueSize = 64
	}
	if c.RequestsPerSecond <= 0 {
		c.RequestsPerSecond = 50
	}
	if c.Burst <= 0 {
		c.Burst = 100
	}
	if c.MaxLeasesPerPrincipal <= 0 {
		c.MaxLeasesPerPrincipal = 10000
	}
	if c.MaxReplay <= 0 {
		c.MaxReplay = 10000
	}
	if c.MaxClasses <= 0 {
		c.MaxClasses = 100000
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return c
}
