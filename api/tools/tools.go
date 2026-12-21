// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build tools

// Package tools pins the protobuf code generators. buf.gen.yaml runs them
// with go run, so their versions come from this module's go.mod and
// generation does not depend on remote plugins or on anything installed on
// the machine.
package tools

import (
	_ "google.golang.org/grpc/cmd/protoc-gen-go-grpc"
	_ "google.golang.org/protobuf/cmd/protoc-gen-go"
)
