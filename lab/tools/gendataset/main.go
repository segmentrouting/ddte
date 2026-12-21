// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Command gendataset builds a GoBMP-format dataset from a containerlab
// topology file, or from a synthetic ring or grid, plus a parameters file.
//
//	go run ./lab/tools/gendataset -topology lab/datasets/srv6-labs-7-node/topology.yaml \
//	    -params lab/datasets/srv6-labs-7-node/params.yaml -out lab/datasets/srv6-labs-7-node
//	go run ./lab/tools/gendataset -synthetic ring:100 -out /tmp/ring-100
package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/segmentrouting/ddte/lab/generator"
)

func main() {
	topo := flag.String("topology", "", "containerlab topology file")
	synth := flag.String("synthetic", "", "synthetic topology instead of a file: ring:<n> or grid:<rows>x<cols>")
	params := flag.String("params", "", "parameters file (optional)")
	out := flag.String("out", "", "directory to write gobmp/ and manifest.yaml into")
	flag.Parse()
	if err := run(*topo, *synth, *params, *out); err != nil {
		fmt.Fprintln(os.Stderr, "gendataset:", err)
		os.Exit(1)
	}
}

func run(topoFile, synth, paramsFile, out string) error {
	if out == "" || (topoFile == "") == (synth == "") {
		return fmt.Errorf("usage: gendataset (-topology <file> | -synthetic ring:<n>|grid:<r>x<c>) [-params <file>] -out <dir>")
	}
	var t *generator.Topology
	var err error
	if topoFile != "" {
		t, err = generator.LoadContainerlab(topoFile)
	} else {
		t, err = parseSynthetic(synth)
	}
	if err != nil {
		return err
	}
	p, err := generator.LoadParams(paramsFile)
	if err != nil {
		return err
	}
	d, err := generator.Generate(t, p)
	if err != nil {
		return err
	}
	if err := d.Write(out); err != nil {
		return err
	}
	total := 0
	for _, n := range d.Manifest.Topics {
		total += n
	}
	fmt.Printf("%s: %d routers, %d links, %d messages written to %s\n", d.Manifest.Dataset, len(t.Nodes), len(t.Links), total, out)
	return nil
}

func parseSynthetic(spec string) (*generator.Topology, error) {
	kind, arg, _ := strings.Cut(spec, ":")
	switch kind {
	case "ring":
		n, err := strconv.Atoi(arg)
		if err != nil {
			return nil, fmt.Errorf("ring:<n>: %w", err)
		}
		return generator.Ring(n)
	case "grid":
		r, c, ok := strings.Cut(arg, "x")
		rows, err1 := strconv.Atoi(r)
		cols, err2 := strconv.Atoi(c)
		if !ok || err1 != nil || err2 != nil {
			return nil, fmt.Errorf("grid:<rows>x<cols>, got %q", spec)
		}
		return generator.Grid(rows, cols)
	}
	return nil, fmt.Errorf("unknown synthetic topology %q", spec)
}
