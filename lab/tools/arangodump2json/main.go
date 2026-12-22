// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Command arangodump2json converts an arangodump directory (what `arangodump`
// writes: one `<collection>_<hash>.data.json.gz` per collection, one document
// per line) into the layout of lab/datasets/*/arango: one `<collection>.json`
// holding a JSON array, one document per line, in the dump's order and with
// each document's bytes unchanged. Empty collections are skipped, as in the
// existing exports. An encrypted dump is refused.
//
//	go run ./lab/tools/arangodump2json -in lab/datasets/arangoexport -out lab/datasets/srv6-labs-22-2026-12/arango
package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var dataFile = regexp.MustCompile(`^(.+)_[0-9a-f]{32}\.data\.json\.gz$`)

func main() {
	in := flag.String("in", "", "arangodump directory")
	out := flag.String("out", "", "directory to write <collection>.json files to")
	flag.Parse()
	if *in == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: arangodump2json -in <dump dir> -out <arango dir>")
		os.Exit(2)
	}
	counts, err := convert(*in, *out)
	if err != nil {
		fmt.Fprintln(os.Stderr, "arangodump2json:", err)
		os.Exit(1)
	}
	names := make([]string, 0, len(counts))
	for n := range counts {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Printf("%-24s %5d\n", n, counts[n])
	}
}

// convert writes one JSON array file per non-empty collection and returns the
// number of documents in each.
func convert(in, out string) (map[string]int, error) {
	if b, err := os.ReadFile(filepath.Join(in, "ENCRYPTION")); err == nil && strings.TrimSpace(string(b)) != "none" {
		return nil, fmt.Errorf("the dump is encrypted (%q)", strings.TrimSpace(string(b)))
	}
	files, err := filepath.Glob(filepath.Join(in, "*.data.json.gz"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no *.data.json.gz files in %s", in)
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, f := range files {
		m := dataFile.FindStringSubmatch(filepath.Base(f))
		if m == nil {
			return nil, fmt.Errorf("unexpected file name %s", filepath.Base(f))
		}
		docs, err := readDocs(f)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(f), err)
		}
		if len(docs) == 0 {
			continue
		}
		var buf bytes.Buffer
		buf.WriteString("[\n")
		for i, d := range docs {
			buf.WriteString("  ")
			buf.Write(d)
			if i < len(docs)-1 {
				buf.WriteString(",")
			}
			buf.WriteString("\n")
		}
		buf.WriteString("]\n")
		if err := os.WriteFile(filepath.Join(out, m[1]+".json"), buf.Bytes(), 0o644); err != nil {
			return nil, err
		}
		counts[m[1]] = len(docs)
	}
	return counts, nil
}

// readDocs returns each non-empty line of a gzip file, checked to be JSON.
func readDocs(path string) ([][]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer func() { _ = zr.Close() }()
	var docs [][]byte
	sc := bufio.NewScanner(zr)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if !json.Valid(line) {
			return nil, fmt.Errorf("line %d is not JSON", len(docs)+1)
		}
		docs = append(docs, append([]byte(nil), line...))
	}
	return docs, sc.Err()
}
