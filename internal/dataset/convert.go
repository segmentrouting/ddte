// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package dataset

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// arangoFields are the document fields ArangoDB adds to every record. They are
// the only thing conversion removes.
var arangoFields = map[string]bool{"_id": true, "_key": true, "_rev": true}

// StripArangoFields returns the JSON object with its top-level ArangoDB fields
// (_id, _key, _rev) removed. Everything else is kept exactly as it was: key
// order, number text and string escapes, so a record stays a message as GoBMP
// published it. The result is compact, on one line.
func StripArangoFields(record []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(record))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("record is not a JSON object: %w", errOrNot(err))
	}
	var out bytes.Buffer
	out.WriteByte('{')
	first := true
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("reading key: %w", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("unexpected token %v where a key was expected", keyTok)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, fmt.Errorf("reading value of %q: %w", key, err)
		}
		if arangoFields[key] {
			continue
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		k, err := marshalNoEscape(key)
		if err != nil {
			return nil, err
		}
		out.Write(k)
		out.WriteByte(':')
		if err := json.Compact(&out, raw); err != nil {
			return nil, fmt.Errorf("compacting value of %q: %w", key, err)
		}
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

func errOrNot(err error) error {
	if err != nil {
		return err
	}
	return errors.New("first token is not '{'")
}

// marshalNoEscape quotes a string without Go's HTML escaping, which would
// change keys that contain <, > or &.
func marshalNoEscape(s string) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// ConvertCollection reads an ArangoDB collection export, a JSON array of
// records, and writes one JSON Lines message per record, in the order the
// export lists them. It returns the number of records written. It never sorts:
// an export's order is not arrival order, and the topology service has to cope
// with any order.
func ConvertCollection(r io.Reader, w io.Writer) (int, error) {
	dec := json.NewDecoder(bufio.NewReader(r))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return 0, fmt.Errorf("collection is not a JSON array: %w", errOrNot(err))
	}
	bw := bufio.NewWriter(w)
	n := 0
	for dec.More() {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return n, fmt.Errorf("record %d: %w", n, err)
		}
		line, err := StripArangoFields(raw)
		if err != nil {
			return n, fmt.Errorf("record %d: %w", n, err)
		}
		if _, err := bw.Write(line); err != nil {
			return n, err
		}
		if err := bw.WriteByte('\n'); err != nil {
			return n, err
		}
		n++
	}
	return n, bw.Flush()
}

// Convert turns every topic's ArangoDB collection in arangoDir into a JSON
// Lines file in outDir, and returns the message count per topic.
func Convert(arangoDir, outDir string) (map[string]int, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, t := range Topics() {
		n, err := convertFile(filepath.Join(arangoDir, t.Collection+".json"), filepath.Join(outDir, FileName(t.Name)))
		if err != nil {
			return nil, fmt.Errorf("topic %s: %w", t.Name, err)
		}
		counts[t.Name] = n
	}
	return counts, nil
}

func convertFile(in, out string) (int, error) {
	src, err := os.Open(in)
	if err != nil {
		return 0, err
	}
	defer func() { _ = src.Close() }() // read-only; nothing to lose on close
	dst, err := os.Create(out)
	if err != nil {
		return 0, err
	}
	n, err := ConvertCollection(src, dst)
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	return n, err
}
