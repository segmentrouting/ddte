#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DDTE Authors
#
# Developer Certificate of Origin check: every commit in BASE..HEAD must carry a
# Signed-off-by trailer naming its author, as `git commit -s` writes it. Merge
# commits are skipped. Usage: check-dco.sh <base-rev> <head-rev>
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "usage: $0 <base-rev> <head-rev>" >&2
  exit 2
fi
base=$1
head=$2

bad=0
checked=0
while read -r sha; do
  [ -n "$sha" ] || continue
  checked=$((checked + 1))
  author=$(git log -1 --format='%an <%ae>' "$sha")
  # --parse reads only the trailer block at the end of the message, so a
  # Signed-off-by line quoted in the body does not count.
  if git log -1 --format=%B "$sha" | git interpret-trailers --parse |
    grep -Fxq "Signed-off-by: $author"; then
    continue
  fi
  bad=$((bad + 1))
  printf 'FAIL  %s  %s\n      missing "Signed-off-by: %s"\n' \
    "$(git log -1 --format='%h' "$sha")" "$(git log -1 --format=%s "$sha")" "$author"
done < <(git rev-list --no-merges "$base..$head")

if [ "$bad" -gt 0 ]; then
  cat <<MSG

$bad of $checked commit(s) lack a Signed-off-by line from their author.
Sign off with 'git commit -s --amend' for the last commit, or for the whole
branch: git rebase --signoff <base> && git push --force-with-lease
See CONTRIBUTING.md, "Sign your commits (DCO)".
MSG
  exit 1
fi
echo "DCO: all $checked commit(s) are signed off."
