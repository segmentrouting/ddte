// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package main

import (
	"os"
	"strings"
	"testing"
)

const classes = `
ddte: [ddte.common, ddte.registry]
platform: [ddte.identity]
mixed: [ddte.topology]
`

func TestCheckFile(t *testing.T) {
	c, err := parseClassification([]byte(classes))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, src, want string
	}{
		{"ddte imports ddte", "package ddte.registry.v1alpha1;\nimport \"ddte/common/v1alpha1/common.proto\";\n", ""},
		{"ddte imports itself", "package ddte.registry.v1alpha1;\nimport \"ddte/registry/v1alpha1/bandwidth.proto\";\n", ""},
		{"ddte imports third party", "package ddte.common.v1alpha1;\nimport \"google/protobuf/duration.proto\";\n", ""},
		{"ddte imports platform", "package ddte.registry.v1alpha1;\nimport \"ddte/identity/v1alpha1/identity.proto\";\n", "never imports the platform's"},
		{"ddte imports mixed", "package ddte.common.v1alpha1;\nimport \"ddte/topology/v1alpha1/topology.proto\";\n", "mixed package ddte.topology"},
		{"platform imports ddte", "package ddte.identity.v1alpha1;\nimport \"ddte/common/v1alpha1/common.proto\";\n", ""},
		{"mixed imports ddte", "package ddte.topology.v1alpha1;\nimport \"ddte/common/v1alpha1/common.proto\";\n", ""},
		{"unclassified package", "package ddte.newthing.v1alpha1;\n", "not classified"},
		{"unclassified import", "package ddte.registry.v1alpha1;\nimport \"ddte/newthing/v1alpha1/x.proto\";\n", "imports ddte.newthing, which is not classified"},
		{"no package", "syntax = \"proto3\";\n", "no package statement"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Join(checkFile("f.proto", tc.src, c), "\n")
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Errorf("got %q, want it to contain %q", got, tc.want)
			}
		})
	}
}

func TestParseClassificationRejects(t *testing.T) {
	for name, src := range map[string]string{
		"unknown kind": "other: [ddte.x]\n",
		"duplicate":    "ddte: [ddte.x]\nplatform: [ddte.x]\n",
	} {
		if _, err := parseClassification([]byte(src)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// TestRealTree checks the repository's own protos against api/packages.yaml.
func TestRealTree(t *testing.T) {
	src, err := os.ReadFile("../../../api/packages.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := parseClassification(src)
	if err != nil {
		t.Fatal(err)
	}
	problems, err := check("../../../api/proto", c)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
}
