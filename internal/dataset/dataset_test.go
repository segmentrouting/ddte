// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package dataset

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// recordedDatasets are the recorded datasets these tests check, under
// lab/datasets, relative to this package.
var recordedDatasets = []string{"srv6-labs-22", "srv6-labs-22-2026-12"}

// forEachDataset runs f as a subtest for each recorded dataset, with the path
// of its directory.
func forEachDataset(t *testing.T, f func(t *testing.T, datasetDir string)) {
	t.Helper()
	for _, name := range recordedDatasets {
		t.Run(name, func(t *testing.T) { f(t, filepath.Join("..", "..", "lab", "datasets", name)) })
	}
}

// topKeys returns the top-level keys of a JSON object in the order they appear.
func topKeys(t *testing.T, raw []byte) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return keys
}

// decode parses a JSON object, keeping numbers as text so large values are
// compared exactly.
func decode(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("%v in %.80s", err, raw)
	}
	return m
}

// TestGoBMPFilesMatchArangoExport is the brief's processing check: every
// message is identical to its source record apart from _id, _key and _rev, in
// the same order, with the same key order inside each record.
func TestGoBMPFilesMatchArangoExport(t *testing.T) {
	forEachDataset(t, func(t *testing.T, datasetDir string) {
		for _, topic := range Topics() {
			t.Run(topic.Name, func(t *testing.T) {
				src, err := os.ReadFile(filepath.Join(datasetDir, "arango", topic.Collection+".json"))
				if err != nil {
					t.Fatal(err)
				}
				var records []json.RawMessage
				if err := json.Unmarshal(src, &records); err != nil {
					t.Fatal(err)
				}
				var got [][]byte
				err = EachMessage(filepath.Join(datasetDir, "gobmp", FileName(topic.Name)), func(b []byte) error {
					got = append(got, bytes.Clone(b))
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				if len(got) != len(records) {
					t.Fatalf("%d messages, want %d", len(got), len(records))
				}
				for i, rec := range records {
					want := decode(t, rec)
					for f := range arangoFields {
						delete(want, f)
					}
					if !reflect.DeepEqual(decode(t, got[i]), want) {
						t.Fatalf("message %d differs from its source record", i)
					}
					var wantKeys []string
					for _, k := range topKeys(t, rec) {
						if !arangoFields[k] {
							wantKeys = append(wantKeys, k)
						}
					}
					if !slices.Equal(topKeys(t, got[i]), wantKeys) {
						t.Fatalf("message %d has its keys in a different order", i)
					}
				}
			})
		}
	})
}

func TestGoBMPDirHoldsExactlyTheTopicFiles(t *testing.T) {
	forEachDataset(t, func(t *testing.T, datasetDir string) {
		entries, err := os.ReadDir(filepath.Join(datasetDir, "gobmp"))
		if err != nil {
			t.Fatal(err)
		}
		var got, want []string
		for _, e := range entries {
			got = append(got, e.Name())
		}
		for _, topic := range Topics() {
			want = append(want, FileName(topic.Name))
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("gobmp/ holds %v, want %v", got, want)
		}
	})
}

// TestConvertIsReproducible re-runs the conversion and compares it, byte for
// byte, with the committed files, so they cannot drift from the export.
func TestConvertIsReproducible(t *testing.T) {
	forEachDataset(t, func(t *testing.T, datasetDir string) {
		out := t.TempDir()
		if _, err := Convert(filepath.Join(datasetDir, "arango"), out); err != nil {
			t.Fatal(err)
		}
		for _, topic := range Topics() {
			want, err := os.ReadFile(filepath.Join(out, FileName(topic.Name)))
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(datasetDir, "gobmp", FileName(topic.Name)))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("%s is not what the converter produces from the export; rerun lab/tools/arango2gobmp", FileName(topic.Name))
			}
		}
	})
}

func TestManifestMatchesDataset(t *testing.T) {
	forEachDataset(t, func(t *testing.T, datasetDir string) {
		m, err := LoadManifest(filepath.Join(datasetDir, "manifest.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if m.Dataset != filepath.Base(datasetDir) {
			t.Errorf("dataset = %q, want %q", m.Dataset, filepath.Base(datasetDir))
		}
		gobmp := filepath.Join(datasetDir, "gobmp")

		counts, err := TopicCounts(gobmp)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(counts, m.Topics) {
			t.Errorf("topic counts from the files = %v\nmanifest = %v", counts, m.Topics)
		}

		model, err := ComputeModel(gobmp)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(model, m.Model) {
			t.Errorf("model counts from the messages = %+v\nmanifest = %+v", model, m.Model)
		}
	})
}
