// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

// Command genlab writes the setup script of every node of the end-to-end lab
// from the lab's topology and params files, the same inputs gendataset uses.
//
//	go run ./lab/tools/genlab -topology lab/e2e/topology.yaml -params lab/e2e/params.yaml -out lab/e2e/nodes
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/segmentrouting/dsdn/lab/generator"
	"github.com/segmentrouting/dsdn/lab/labgen"
)

func main() {
	topo := flag.String("topology", "", "containerlab topology file")
	params := flag.String("params", "", "parameters file")
	out := flag.String("out", "", "directory to write <node>.sh files into")
	flag.Parse()
	if err := run(*topo, *params, *out); err != nil {
		fmt.Fprintln(os.Stderr, "genlab:", err)
		os.Exit(1)
	}
}

func run(topoFile, paramsFile, out string) error {
	if topoFile == "" || paramsFile == "" || out == "" {
		return fmt.Errorf("usage: genlab -topology <file> -params <file> -out <dir>")
	}
	t, err := generator.LoadContainerlab(topoFile)
	if err != nil {
		return err
	}
	p, err := generator.LoadParams(paramsFile)
	if err != nil {
		return err
	}
	plan, err := generator.BuildPlan(t, p)
	if err != nil {
		return err
	}
	scripts, err := labgen.Scripts(plan)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	var names []string
	for n, s := range scripts {
		names = append(names, n)
		if err := os.WriteFile(filepath.Join(out, n+".sh"), []byte(s), 0o755); err != nil { //nolint:gosec // scripts are meant to be executable
			return err
		}
	}
	sort.Strings(names)
	fmt.Printf("%d scripts written to %s: %v\n", len(names), out, names)
	return nil
}
