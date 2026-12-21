// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package dataset

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// SetStringField returns the JSON object with the value of a top-level string
// field replaced. Key order, number text and every other value are kept as they
// were. It fails if the field is missing, because every GoBMP message carries
// the fields the replay collector edits ("timestamp", "action"), so a missing
// one means the input is not a GoBMP message.
func SetStringField(record []byte, key, value string) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(record))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("record is not a JSON object: %w", errOrNot(err))
	}
	var out bytes.Buffer
	out.WriteByte('{')
	found := false
	for first := true; dec.More(); first = false {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("reading key: %w", err)
		}
		k, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("unexpected token %v where a key was expected", keyTok)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, fmt.Errorf("reading value of %q: %w", k, err)
		}
		if !first {
			out.WriteByte(',')
		}
		qk, err := marshalNoEscape(k)
		if err != nil {
			return nil, err
		}
		out.Write(qk)
		out.WriteByte(':')
		if k == key && !found {
			found = true
			qv, err := marshalNoEscape(value)
			if err != nil {
				return nil, err
			}
			out.Write(qv)
			continue
		}
		if err := json.Compact(&out, raw); err != nil {
			return nil, fmt.Errorf("compacting value of %q: %w", k, err)
		}
	}
	if !found {
		return nil, fmt.Errorf("record has no %q field", key)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}
