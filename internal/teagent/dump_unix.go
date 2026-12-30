// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build unix

package teagent

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
)

// dumpOnSignal writes the topology dump each time the agent receives SIGUSR1,
// until ctx ends.
func dumpOnSignal(ctx context.Context, b *TopologyBuilder, path string, log *slog.Logger) error {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGUSR1)
	defer signal.Stop(ch)
	log.Warn("DEV MODE: the topology is written to a file on SIGUSR1", "path", path)
	for {
		select {
		case <-ch:
			dumpAndLog(path, b, log)
		case <-ctx.Done():
			return nil
		}
	}
}
