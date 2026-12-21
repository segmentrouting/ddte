// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package dataset

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
)

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

// maxMessage bounds one JSON Lines message. GoBMP messages are a few
// kilobytes; the bound only stops a corrupt file from exhausting memory.
const maxMessage = 16 << 20

// EachMessage calls fn with every message in a JSON Lines file, in file order.
// The slice is only valid until fn returns. Blank lines are skipped.
func EachMessage(path string, fn func(line []byte) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }() // read-only; nothing to lose on close
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), maxMessage)
	for line := 1; sc.Scan(); line++ {
		b := bytes.TrimSpace(sc.Bytes())
		if len(b) == 0 {
			continue
		}
		if err := fn(b); err != nil {
			return fmt.Errorf("%s:%d: %w", path, line, err)
		}
	}
	return sc.Err()
}
