// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build !unix

package teagent

import (
	"context"
	"log/slog"
)

// dumpOnSignal does nothing where there is no SIGUSR1.
func dumpOnSignal(ctx context.Context, _ *TopologyBuilder, _ string, log *slog.Logger) error {
	log.Warn("the topology dump needs SIGUSR1, which this platform lacks")
	<-ctx.Done()
	return nil
}
