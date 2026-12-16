// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package natsconn

import (
	"context"
	"errors"
	"fmt"

	"github.com/nats-io/nats.go/jetstream"
)

// EnsureStream creates the JetStream stream if it does not exist. An existing
// stream is left as it is, so another deployment's retention and replication
// settings are not overwritten.
func EnsureStream(ctx context.Context, js jetstream.JetStream, name string, subjects []string) error {
	_, err := js.Stream(ctx, name)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, jetstream.ErrStreamNotFound):
		if _, err := js.CreateStream(ctx, jetstream.StreamConfig{Name: name, Subjects: subjects}); err != nil {
			return fmt.Errorf("creating stream %s: %w", name, err)
		}
		return nil
	default:
		return fmt.Errorf("looking up stream %s: %w", name, err)
	}
}
