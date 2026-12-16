#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DSDN Authors
#
# Checks that the vendored protos are exactly the files at the pinned upstream
# commit. Without arguments it compares them with SHA256SUMS (offline). With
# --upstream it also clones the upstream repository at the commit in UPSTREAM and
# compares the files themselves, so SHA256SUMS cannot drift from upstream.
set -euo pipefail
cd "$(dirname "$0")"

(cd proto && shasum -a 256 -c ../SHA256SUMS)
# A file that is not listed is also a change.
[ "$(ls proto | wc -l | tr -d ' ')" = "$(wc -l < SHA256SUMS | tr -d ' ')" ] || {
	echo "proto/ holds files that SHA256SUMS does not list" >&2
	exit 1
}

if [ "${1:-}" = "--upstream" ]; then
	. ./UPSTREAM
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	git clone --quiet "$repository" "$tmp/up"
	git -C "$tmp/up" checkout --quiet "$commit"
	for f in proto/*.proto; do
		cmp "$f" "$tmp/up/$path/$(basename "$f")"
	done
fi
echo "vendored Service Layer protos match commit ${commit:-the pinned commit}"
