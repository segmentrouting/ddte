// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build !linux

package agentlinux

import "errors"

// NewKernel is not available off Linux: seg6 routes exist only there.
func NewKernel(int) (Kernel, error) {
	return nil, errors.New("the Linux agent programs seg6 routes and runs only on Linux")
}
