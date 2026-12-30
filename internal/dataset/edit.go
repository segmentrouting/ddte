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
	return editFields(record, key, value, nil)
}

// editFields sets one string field and drops the fields named in drop, keeping
// everything else as it was. A missing field to set is an error.
func editFields(record []byte, key, value string, drop map[string]bool) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(record))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("record is not a JSON object: %w", errOrNot(err))
	}
	var out bytes.Buffer
	out.WriteByte('{')
	found := false
	for dec.More() {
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
		if drop[k] {
			continue
		}
		if out.Len() > 1 { // something is already written after the opening brace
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

// linkIDFields are the fields GoBMP's withdrawal of a link leaves out.
var linkIDFields = map[string]bool{"local_link_id": true, "remote_link_id": true}

// Withdrawal returns the recorded message as GoBMP publishes its withdrawal:
// action "del", and for a link without the local and remote link IDs, which a
// withdrawal does not carry (a live capture shows only the interface
// addresses). A link-down replayed from the export has to look like that, or
// it would test a message GoBMP never sends.
func Withdrawal(topic string, record []byte) ([]byte, error) {
	var drop map[string]bool
	if topic == "ls_link" {
		drop = linkIDFields
	}
	return editFields(record, "action", "del", drop)
}
