// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package gobmp

import "testing"

// BenchmarkNormalizeSRv6Labs22 normalizes the whole srv6-labs-22 dataset, as
// the replay collector's ingest does. Not a gate: it shows whether a change
// to the normalizer slows ingest noticeably.
func BenchmarkNormalizeSRv6Labs22(b *testing.B) {
	msgs := load(b, "srv6-labs-22")
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		n := New(nil)
		for _, m := range msgs {
			if _, err := n.Apply(m); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// BenchmarkNormalizeSRv6Labs22Batch is the same as one batch.
func BenchmarkNormalizeSRv6Labs22Batch(b *testing.B) {
	msgs := load(b, "srv6-labs-22")
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		n := New(nil)
		if _, err := n.ApplyBatch(msgs); err != nil {
			b.Fatal(err)
		}
	}
}
