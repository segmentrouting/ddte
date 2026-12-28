// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package repocheck

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	// latestTag matches an image reference that ends in :latest.
	latestTag = regexp.MustCompile(`[\w./-]+:latest\b`)
	// gobmpRef matches a goBMP image reference and captures what follows the name.
	gobmpRef = regexp.MustCompile(`sbezverk/gobmp(\S*)`)
	// pinned is the form a goBMP image must have: a digest, not a tag.
	pinned = regexp.MustCompile(`^@sha256:[0-9a-f]{64}$`)
)

// imageProblem returns why a line of a deployment file names an image that
// is not pinned as AGENTS.md and the goBMP decision require, or "" if it is
// fine. Nothing ships as :latest, and goBMP, which an outside project builds
// and we cannot rebuild, is pinned by digest.
func imageProblem(line string) string {
	if latestTag.MatchString(line) {
		return "uses :latest"
	}
	if m := gobmpRef.FindStringSubmatch(line); m != nil && !pinned.MatchString(m[1]) {
		return "does not pin the goBMP image by digest"
	}
	return ""
}

func TestImageProblem(t *testing.T) {
	digest := "@sha256:27aafcaf19fd9f63230c19f88a42e5fdf7e47ea3e20112f47bac059053dd8707"
	for _, tc := range []struct {
		name, line string
		want       bool
	}{
		{"digest", "image: ghcr.io/sbezverk/gobmp" + digest, false},
		{"latest", "image: ghcr.io/sbezverk/gobmp:latest", true},
		{"other latest", "image: nats:latest", true},
		{"tag", "image: ghcr.io/sbezverk/gobmp:v1.0.2", true},
		{"no tag", "image: ghcr.io/sbezverk/gobmp", true},
		{"short digest", "image: ghcr.io/sbezverk/gobmp@sha256:27aafcaf", true},
		{"pinned tag elsewhere", "image: nats:2.11-alpine", false},
		{"unrelated", "replicas: 1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := imageProblem(tc.line) != ""; got != tc.want {
				t.Errorf("imageProblem(%q) = %q, want a problem: %v", tc.line, imageProblem(tc.line), tc.want)
			}
		})
	}
}

// TestDeployImagesArePinned checks every deployment file.
func TestDeployImagesArePinned(t *testing.T) {
	root, err := filepath.Abs("../../deploy")
	if err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		switch filepath.Ext(d.Name()) {
		case ".yaml", ".yml", ".tpl":
		default:
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for i, line := range strings.Split(string(src), "\n") {
			if p := imageProblem(line); p != "" {
				t.Errorf("deploy/%s:%d %s: %s", rel, i+1, p, line)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
