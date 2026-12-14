# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DSDN Authors
#
# Minimal Makefile: only the target needed to generate API code. WP0 adds
# build, test, lint and e2e.

.PHONY: generate
# generate rebuilds the committed Go code in api/gen/go from the protos. The
# protoc plugins are pinned in api/go.mod (api/tools/tools.go) and run through
# go run, so nothing needs installing besides buf and Go.
generate:
	cd api && rm -rf gen/go && buf generate
