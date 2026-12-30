// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package sldecode turns the messages of an IOS XR Service Layer BGP-LS
// topology stream (SLBgplsTopo.SLBgplsTopoNotifStream) into the records of
// internal/topology/normalize. It is the decoder for the Service Layer, as
// internal/topology/gobmp is for GoBMP, and the one package besides
// internal/slapi and the capture tool that reads the Service Layer's types:
// they never leave it. The mapping, and what each capture shows, is in
// docs/notes/slapi-bgpls-mapping.md.
//
// Each router is one source of one kind. A Decoder owns a normalize.Normalizer
// and the sources, and offers the calls a feed makes per router: Start, a
// message, End and Lost. It owns no connections, starts no goroutines and
// uses no timers; the feed calls it from one goroutine and tells it the time.
package sldecode
