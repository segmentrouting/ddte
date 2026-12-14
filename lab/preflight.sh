#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DSDN Authors
#
# preflight.sh checks that this machine can run the DSDN end-to-end lab: a
# Linux kernel that forwards uSID (End and End.X with the NEXT-C-SID flavor)
# and an iproute2 that can program it. It installs one End and one End.X
# next-csid route in a throwaway network namespace and fails with a clear
# message if either the tool or the kernel refuses.
#
# The check, not the documentation, decides whether a machine is usable. It is
# the first step of `make e2e` and of the e2e CI job.
#
# Exit status: 0 the machine can run the lab, 1 it cannot, 2 the check could
# not run (not Linux, no root, missing tools).

set -euo pipefail

MIN_MAJOR=6
MIN_MINOR=6

fail() { echo "preflight: FAIL: $*" >&2; exit 1; }
cannot() { echo "preflight: cannot run: $*" >&2; exit 2; }

[ "$(uname -s)" = "Linux" ] ||
  cannot "this needs a Linux kernel ${MIN_MAJOR}.${MIN_MINOR} or later. On macOS, run it inside a Linux VM (see lab/README.md)."
command -v ip >/dev/null || cannot "'ip' (iproute2) not found"
command -v unshare >/dev/null || cannot "'unshare' (util-linux) not found"

# The probe needs CAP_SYS_ADMIN and CAP_NET_ADMIN.
if [ "$(id -u)" -ne 0 ]; then
  command -v sudo >/dev/null || cannot "needs root, and sudo is not available"
  exec sudo -n "$0" "$@" || cannot "needs root: run with sudo, or allow passwordless sudo"
fi

kernel="$(uname -r)"
IFS='.-' read -r major minor _ <<<"${kernel}"
echo "preflight: kernel ${kernel}"
echo "preflight: $(ip -V 2>&1 | head -n1)"

if [ "${major}" -lt "${MIN_MAJOR}" ] ||
  { [ "${major}" -eq "${MIN_MAJOR}" ] && [ "${minor}" -lt "${MIN_MINOR}" ]; }; then
  fail "kernel ${kernel} is older than ${MIN_MAJOR}.${MIN_MINOR}, which End.X with NEXT-C-SID needs"
fi

# probe installs one route in a fresh network namespace, which disappears when
# the shell exits, so there is nothing to clean up.
#   $1 description, $2 route prefix, $3.. the seg6local action and its arguments
probe() {
  local what="$1" prefix="$2"
  shift 2
  local out
  if ! out="$(unshare --net bash -c '
      set -e
      ip link set lo up
      ip -6 route add "$@"
    ' _ "${prefix}" encap seg6local action "$@" flavors next-csid lblen 32 nflen 16 dev lo 2>&1)"; then
    {
      echo "preflight: FAIL: could not install ${what} with the next-csid flavor:"
      echo "${out}" | sed 's/^/preflight:   /'
      echo "preflight: either iproute2 does not know 'flavors next-csid', or the kernel"
      echo "preflight: refused it (it needs ${MIN_MAJOR}.${MIN_MINOR} or later with CONFIG_IPV6_SEG6_LWTUNNEL)."
      echo "preflight: see lab/README.md."
    } >&2
    exit 1
  fi
  echo "preflight: ok: ${what}"
}

# F3216: a 32-bit block and a 16-bit node, so a node locator is a /48.
probe "End (uN)" "fc00:0:1::/48" End
probe "End.X (uA)" "fc00:0:1:e001::/64" End.X nh6 2001:db8::1

echo "preflight: PASS: this machine can run the DSDN lab"
