// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package ctl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// table writes rows with aligned columns, as kubectl does.
func table(w io.Writer, header []string, rows [][]string) {
	tw := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	_, _ = fmt.Fprintln(tw, strings.Join(header, "\t"))
	for _, r := range rows {
		_, _ = fmt.Fprintln(tw, strings.Join(r, "\t"))
	}
	_ = tw.Flush()
}

// pretty renders a message as indented JSON. protojson varies its whitespace
// on purpose between builds, so its output is compacted and indented again to
// keep the CLI's output stable for scripts and tests.
func pretty(m proto.Message, prefix string) (string, error) {
	raw, err := protojson.Marshal(m)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := json.Indent(&b, raw, prefix, "  "); err != nil {
		return "", err
	}
	return b.String(), nil
}

// printOne writes one message as indented JSON.
func printOne(w io.Writer, m proto.Message) error {
	s, err := pretty(m, "")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, s)
	return err
}

// printList writes messages as a JSON array, so a script gets the same shape
// whether there is one item or many.
func printList[M proto.Message](w io.Writer, msgs []M) error {
	if len(msgs) == 0 {
		_, err := fmt.Fprintln(w, "[]")
		return err
	}
	parts := make([]string, 0, len(msgs))
	for _, m := range msgs {
		s, err := pretty(m, "  ")
		if err != nil {
			return err
		}
		parts = append(parts, s)
	}
	_, err := fmt.Fprintf(w, "[\n  %s\n]\n", strings.Join(parts, ",\n  "))
	return err
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
