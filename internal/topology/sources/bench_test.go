// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sources

import (
	"strconv"
	"testing"
	"time"
)

// BenchmarkResendUnchangedSnapshot measures what a periodic resubscribe costs
// when nothing changed: a Start, every entry sent again, an End. It is not a
// gate; it shows whether an unchanged entry allocates.
func BenchmarkResendUnchangedSnapshot(b *testing.B) {
	const entries = 10000
	clk := &clock{t: time.Unix(0, 0)}
	tr, err := New[string, string](Config[string]{
		Kinds:   []Kind{{Name: "sl"}},
		Sources: []SourceConfig{{"a", "sl"}, {"b", "sl"}},
		Equal:   func(x, y string) bool { return x == y },
		Now:     clk.now,
	})
	if err != nil {
		b.Fatal(err)
	}
	a, _ := tr.Source("a")
	other, _ := tr.Source("b")
	keys := make([]string, entries)
	for i := range keys {
		keys[i] = "key-" + strconv.Itoa(i)
		tr.Put(a, keys[i], "value")
		tr.Put(other, keys[i], "value")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		tr.Start(a)
		for _, k := range keys {
			if cs := tr.Put(a, k, "value"); cs != nil {
				b.Fatal("an unchanged entry reported a change")
			}
		}
		if cs := tr.End(a); cs != nil {
			b.Fatal("an unchanged snapshot reported a change")
		}
	}
}
