// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package config

import (
	"errors"
	"io"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

func load(t *testing.T, args []string, env map[string]string) ([]string, error) {
	t.Helper()
	var got []string
	keys := []Key{{Name: "item", Usage: "a repeatable item", SetList: func(vs []string) error {
		for _, v := range vs {
			if v == "bad" {
				return errors.New("bad item")
			}
		}
		got = vs
		return nil
	}}}
	err := Load("t", "T_", keys, args, func(k string) string { return env[k] },
		func(string) ([]byte, error) { return nil, errors.New("no files") },
		func(*yaml.Decoder) error { return nil }, io.Discard)
	return got, err
}

func TestARepeatableKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		env  map[string]string
		want []string
		err  bool
	}{
		{"none", nil, nil, nil, false},
		{"a flag repeated", []string{"-item", "a=1", "-item", "b=2"}, nil, []string{"a=1", "b=2"}, false},
		{"an environment list", nil, map[string]string{"T_ITEM": "a=1, b=2,"}, []string{"a=1", "b=2"}, false},
		{"flags replace the environment", []string{"-item", "c=3"}, map[string]string{"T_ITEM": "a=1,b=2"}, []string{"c=3"}, false},
		{"a bad flag value", []string{"-item", "bad"}, nil, nil, true},
		{"a bad environment value", nil, map[string]string{"T_ITEM": "a,bad"}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := load(t, tc.args, tc.env)
			if (err != nil) != tc.err {
				t.Fatalf("err = %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
