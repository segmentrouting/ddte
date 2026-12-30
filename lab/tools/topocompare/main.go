// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Command topocompare compares a TE agent's graph dump with the platform's
// topology: the live check of roadmap item 1a. It compares the IGP elements of
// both by key and, for each, by the fields path computation reads (see
// internal/topology/parity), and exits 1 if they differ.
//
//	ddtectl topology show -o json > platform.json
//	kill -USR1 $(pidof ddte-te-agent)        # the agent writes its dump
//	go run ./lab/tools/topocompare agent-dump.json platform.json
package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology/parity"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "topocompare:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: topocompare AGENT-DUMP.json PLATFORM.json")
	}
	agent, err := load(args[0])
	if err != nil {
		return err
	}
	platform, err := load(args[1])
	if err != nil {
		return err
	}
	r, err := parity.Compare(agent, platform, parity.IGP)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%d elements agree, %d only in the agent, %d only on the platform, %d differ\n",
		r.Same, len(r.OnlyA), len(r.OnlyB), len(r.Differ))
	list := func(what string, l []string) {
		if len(l) == 0 {
			return
		}
		shown := l
		if len(shown) > 10 {
			shown = shown[:10]
		}
		_, _ = fmt.Fprintf(out, "\n%s (%d, first %d):\n%s\n", what, len(l), len(shown), strings.Join(shown, "\n"))
	}
	list("only in the agent", r.OnlyA)
	list("only on the platform", r.OnlyB)
	list("differ", r.Differ)
	if !r.Empty() {
		return fmt.Errorf("the topologies differ")
	}
	return nil
}

func load(path string) ([]*topologypb.Element, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	els, err := parity.ReadElements(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return els, nil
}
