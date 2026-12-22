// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package main

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeGz(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := gzip.NewWriter(f)
	if _, err := zw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestConvert(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef"
	in, out := t.TempDir(), filepath.Join(t.TempDir(), "arango")
	if err := os.WriteFile(filepath.Join(in, "ENCRYPTION"), []byte("none"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeGz(t, filepath.Join(in, "ls_node_"+hash+".data.json.gz"), `{"_key":"b","n":2}`+"\n"+`{"_key":"a","n":1}`+"\n")
	writeGz(t, filepath.Join(in, "ls_node_edge_"+hash+".data.json.gz"), `{"_key":"e"}`+"\n")
	writeGz(t, filepath.Join(in, "flowspec_"+hash+".data.json.gz"), "")

	counts, err := convert(in, out)
	if err != nil {
		t.Fatal(err)
	}
	if counts["ls_node"] != 2 || counts["ls_node_edge"] != 1 || len(counts) != 2 {
		t.Fatalf("counts = %v, want ls_node 2 and ls_node_edge 1 (empty flowspec skipped)", counts)
	}
	raw, err := os.ReadFile(filepath.Join(out, "ls_node.json"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "[\n  {\"_key\":\"b\",\"n\":2},\n  {\"_key\":\"a\",\"n\":1}\n]\n"; string(raw) != want {
		t.Errorf("ls_node.json = %q, want %q (dump order and bytes kept)", raw, want)
	}
	var docs []map[string]any
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 2 {
		t.Errorf("output is not a JSON array of 2 documents: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "flowspec.json")); err == nil {
		t.Error("an empty collection was written")
	}
}

func TestConvertRefusals(t *testing.T) {
	enc := t.TempDir()
	if err := os.WriteFile(filepath.Join(enc, "ENCRYPTION"), []byte("aes256"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := convert(enc, t.TempDir()); err == nil {
		t.Error("an encrypted dump was accepted")
	}
	if _, err := convert(t.TempDir(), t.TempDir()); err == nil {
		t.Error("an empty directory was accepted")
	}
	bad := t.TempDir()
	writeGz(t, filepath.Join(bad, "x_0123456789abcdef0123456789abcdef.data.json.gz"), "not json\n")
	if _, err := convert(bad, t.TempDir()); err == nil {
		t.Error("a line that is not JSON was accepted")
	}
}
