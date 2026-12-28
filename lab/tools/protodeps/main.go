// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Command protodeps fails when a DDTE proto package imports a platform or a
// mixed one, or when a proto package is not classified in api/packages.yaml.
// `make lint` runs it from the repository root:
//
//	go run ./lab/tools/protodeps
package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Kinds a package can have.
const (
	kindDDTE     = "ddte"
	kindPlatform = "platform"
	kindMixed    = "mixed"
)

// classification maps a package name without its version (ddte.common) to
// its kind.
type classification map[string]string

// parseClassification reads api/packages.yaml.
func parseClassification(src []byte) (classification, error) {
	var raw map[string][]string
	if err := yaml.Unmarshal(src, &raw); err != nil {
		return nil, err
	}
	c := classification{}
	for kind, names := range raw {
		if kind != kindDDTE && kind != kindPlatform && kind != kindMixed {
			return nil, fmt.Errorf("unknown kind %q: use %s, %s or %s", kind, kindDDTE, kindPlatform, kindMixed)
		}
		for _, n := range names {
			if prev, dup := c[n]; dup {
				return nil, fmt.Errorf("%s is listed as %s and as %s", n, prev, kind)
			}
			c[n] = kind
		}
	}
	return c, nil
}

var (
	packageRE = regexp.MustCompile(`(?m)^package\s+([\w.]+)\s*;`)
	importRE  = regexp.MustCompile(`(?m)^import\s+(?:public\s+|weak\s+)?"([^"]+)"\s*;`)
	versionRE = regexp.MustCompile(`\.v\d+\w*$`)
)

// unversioned turns ddte.common.v1alpha1 into ddte.common.
func unversioned(pkg string) string { return versionRE.ReplaceAllString(pkg, "") }

// importedPackage returns the unversioned package a ddte/ import path belongs
// to (ddte/common/v1alpha1/common.proto is ddte.common), and false for any
// other import.
func importedPackage(path string) (string, bool) {
	parts := strings.Split(path, "/")
	if len(parts) < 4 || parts[0] != "ddte" {
		return "", false
	}
	return parts[0] + "." + parts[1], true
}

// checkFile returns the problems in one proto file's source.
func checkFile(name, src string, c classification) []string {
	m := packageRE.FindStringSubmatch(src)
	if m == nil {
		return []string{name + ": no package statement"}
	}
	pkg := unversioned(m[1])
	kind, ok := c[pkg]
	if !ok {
		return []string{fmt.Sprintf("%s: package %s is not classified in api/packages.yaml", name, pkg)}
	}
	if kind != kindDDTE {
		return nil
	}
	var out []string
	for _, im := range importRE.FindAllStringSubmatch(src, -1) {
		dep, ok := importedPackage(im[1])
		if !ok || dep == pkg {
			continue
		}
		depKind, known := c[dep]
		switch {
		case !known:
			out = append(out, fmt.Sprintf("%s: imports %s, which is not classified in api/packages.yaml", name, dep))
		case depKind != kindDDTE:
			out = append(out, fmt.Sprintf("%s: DDTE package %s imports %s package %s; a DDTE package never imports the platform's or a mixed one", name, pkg, depKind, dep))
		}
	}
	return out
}

// check walks the proto tree and returns every problem, sorted.
func check(protoDir string, c classification) ([]string, error) {
	var problems []string
	err := filepath.WalkDir(protoDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".proto" {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		problems = append(problems, checkFile(path, string(src), c)...)
		return nil
	})
	sort.Strings(problems)
	return problems, err
}

func main() {
	src, err := os.ReadFile("api/packages.yaml")
	if err != nil {
		fmt.Fprintln(os.Stderr, "protodeps:", err, "(run it from the repository root)")
		os.Exit(2)
	}
	c, err := parseClassification(src)
	if err != nil {
		fmt.Fprintln(os.Stderr, "protodeps: api/packages.yaml:", err)
		os.Exit(2)
	}
	problems, err := check("api/proto", c)
	if err != nil {
		fmt.Fprintln(os.Stderr, "protodeps:", err)
		os.Exit(2)
	}
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, p)
	}
	if len(problems) > 0 {
		os.Exit(1)
	}
}
