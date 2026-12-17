// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package repocheck

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	spdxLine      = "SPDX-License-Identifier: Apache-2.0"
	copyrightLine = "Copyright 2026 The DSDN Authors"
	// headerLines is how many leading lines may hold the header, so a shebang
	// or a build constraint can come first.
	headerLines = 3
)

// skipDirs are directories whose contents are not DSDN source: version control,
// build output, recorded datasets and vendored third-party files.
var skipDirs = map[string]bool{
	".git":     true,
	"bin":      true,
	"datasets": true,
	// Vendored Cisco protos and their generated code keep Cisco's headers.
	"third_party": true,
}

// needsHeader reports whether a file with this base name must carry the
// license header.
func needsHeader(name string) bool {
	switch filepath.Ext(name) {
	case ".go", ".proto", ".sh", ".yml", ".yaml":
		return true
	}
	return name == "Makefile"
}

// hasHeader reports whether the first lines of src hold both header lines.
func hasHeader(src string) bool {
	lines := strings.SplitN(src, "\n", headerLines+1)
	if len(lines) > headerLines {
		lines = lines[:headerLines]
	}
	head := strings.Join(lines, "\n")
	return strings.Contains(head, spdxLine) && strings.Contains(head, copyrightLine)
}

func TestHasHeader(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want bool
	}{
		{"go file", "// " + spdxLine + "\n// " + copyrightLine + "\n\npackage x\n", true},
		{"after shebang", "#!/usr/bin/env bash\n# " + spdxLine + "\n# " + copyrightLine + "\n", true},
		{"spdx only", "// " + spdxLine + "\n\npackage x\n", false},
		{"copyright only", "// " + copyrightLine + "\n\npackage x\n", false},
		{"too far down", "\n\n\n\n// " + spdxLine + "\n// " + copyrightLine + "\n", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasHeader(tt.src); got != tt.want {
				t.Errorf("hasHeader() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestSourceFilesHaveHeader walks the repository and fails for every source
// file that lacks the SPDX and copyright header AGENTS.md requires.
func TestSourceFilesHaveHeader(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !needsHeader(d.Name()) {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !hasHeader(string(src)) {
			rel, _ := filepath.Rel(root, path)
			t.Errorf("%s: missing SPDX and copyright header in the first %d lines", rel, headerLines)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
