// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

// Command arango2gobmp converts a Jalapeno ArangoDB export into GoBMP-format
// JSON Lines files, one per topic. It strips only the ArangoDB document
// fields (_id, _key, _rev) and keeps every record, and its order, otherwise
// untouched.
//
//	go run ./lab/tools/arango2gobmp -in lab/datasets/srv6-labs-22/arango -out lab/datasets/srv6-labs-22/gobmp
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/segmentrouting/dsdn/internal/dataset"
)

func main() {
	in := flag.String("in", "", "directory holding the ArangoDB export (one JSON array per collection)")
	out := flag.String("out", "", "directory to write the JSON Lines files to")
	flag.Parse()
	if *in == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: arango2gobmp -in <arango dir> -out <gobmp dir>")
		os.Exit(2)
	}
	counts, err := dataset.Convert(*in, *out)
	if err != nil {
		fmt.Fprintln(os.Stderr, "arango2gobmp:", err)
		os.Exit(1)
	}
	total := 0
	for _, t := range dataset.Topics() {
		fmt.Printf("%-18s %5d\n", t.Name, counts[t.Name])
		total += counts[t.Name]
	}
	fmt.Printf("%-18s %5d\n", "total", total)
}
