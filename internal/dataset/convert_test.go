// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package dataset

import (
	"bytes"
	"strings"
	"testing"
)

func TestStripArangoFields(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{"strips the three fields, keeps order", `{"_id":"c/1","_key":"1","_rev":"r","action":"add","n":1}`, `{"action":"add","n":1}`, false},
		{"fields in the middle", `{"a":1,"_key":"k","b":2}`, `{"a":1,"b":2}`, false},
		{"only top level", `{"x":{"_key":"inner","_id":"i"},"_key":"1"}`, `{"x":{"_key":"inner","_id":"i"}}`, false},
		{"number text unchanged", `{"a":1.0,"b":1e3,"c":12345678901234567890,"d":-0}`, `{"a":1.0,"b":1e3,"c":12345678901234567890,"d":-0}`, false},
		{"string escapes unchanged", `{"s":"a\\u003cb\\n"}`, `{"s":"a\\u003cb\\n"}`, false},
		{"key is not HTML-escaped", `{"a<b&c":1}`, `{"a<b&c":1}`, false},
		{"pretty input is compacted", "{\n  \"_key\": \"1\",\n  \"a\": [1, 2],\n  \"b\": {\"c\": true}\n}", `{"a":[1,2],"b":{"c":true}}`, false},
		{"nothing left", `{"_id":"x","_key":"y","_rev":"z"}`, `{}`, false},
		{"empty object", `{}`, `{}`, false},
		{"not an object", `[1,2]`, "", true},
		{"truncated", `{"a":`, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := StripArangoFields([]byte(tt.in))
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if string(got) != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestConvertCollection(t *testing.T) {
	t.Run("keeps export order and counts", func(t *testing.T) {
		in := `[{"_key":"3","n":3},{"_key":"1","n":1},{"_key":"2","n":2}]`
		var out bytes.Buffer
		n, err := ConvertCollection(strings.NewReader(in), &out)
		if err != nil {
			t.Fatal(err)
		}
		want := "{\"n\":3}\n{\"n\":1}\n{\"n\":2}\n"
		if n != 3 || out.String() != want {
			t.Errorf("n=%d out=%q, want n=3 out=%q", n, out.String(), want)
		}
	})
	t.Run("empty collection", func(t *testing.T) {
		var out bytes.Buffer
		n, err := ConvertCollection(strings.NewReader("[]"), &out)
		if err != nil || n != 0 || out.Len() != 0 {
			t.Errorf("n=%d len=%d err=%v", n, out.Len(), err)
		}
	})
	t.Run("not an array", func(t *testing.T) {
		if _, err := ConvertCollection(strings.NewReader(`{"a":1}`), &bytes.Buffer{}); err == nil {
			t.Error("expected an error")
		}
	})
	t.Run("bad record is reported with its index", func(t *testing.T) {
		_, err := ConvertCollection(strings.NewReader(`[{"a":1},[2]]`), &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "record 1") {
			t.Errorf("error = %v, want one naming record 1", err)
		}
	})
}

func TestSetStringField(t *testing.T) {
	tests := []struct {
		name, in, key, val, want, wantErr string
	}{
		{name: "replaces in place, order kept", in: `{"a":1,"timestamp":"old","b":[1, 2]}`, key: "timestamp", val: "new", want: `{"a":1,"timestamp":"new","b":[1,2]}`},
		{name: "number text kept", in: `{"n":1.50,"action":"add"}`, key: "action", val: "del", want: `{"n":1.50,"action":"del"}`},
		{name: "html characters not escaped", in: `{"k<":"a&b","action":"add"}`, key: "action", val: "x<y", want: `{"k<":"a&b","action":"x<y"}`},
		{name: "missing field", in: `{"a":1}`, key: "action", val: "del", wantErr: "no \"action\" field"},
		{name: "not an object", in: `[1]`, key: "a", val: "b", wantErr: "not a JSON object"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SetStringField([]byte(tc.in), tc.key, tc.val)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || string(got) != tc.want {
				t.Fatalf("got %s, %v; want %s", got, err, tc.want)
			}
		})
	}
}

func TestWithdrawal(t *testing.T) {
	const link = `{"action":"add","local_link_id":3,"igp_router_id":"a","remote_link_id":5,"local_link_ip":"x"}`
	tests := []struct{ name, topic, in, want string }{
		{"link loses its IDs", "ls_link", link, `{"action":"del","igp_router_id":"a","local_link_ip":"x"}`},
		{"first field dropped", "ls_link", `{"local_link_id":3,"action":"add","b":1}`, `{"action":"del","b":1}`},
		{"other topics keep every field", "ls_node", `{"action":"add","local_link_id":3}`, `{"action":"del","local_link_id":3}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Withdrawal(tc.topic, []byte(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}
