// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package sources tracks which topology source holds which element, so an
// element lasts while at least one source holds it and goes when the last one
// lets it go. It is shared: the platform's BMP adapter uses it, and so will the
// TE agent's feeds, which is why it depends on nothing else in this repository.
//
// A source is whatever sends topology over one session: a BMP peer, a Service
// Layer subscription to one router. A source can be lost, which keeps what it
// held for a hold-down so that a quick reconnect does not flap the topology,
// and it can come back or restart its feed, which marks what it held so that
// whatever it does not send again within a window is swept. Time is passed in,
// never read, so every behavior is testable without waiting.
package sources
