#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DDTE Authors
#
# Brings the compose stack up with the 5-node dataset, asks it for the two paths
# the lab test uses through ddtectl, checks the carriers, and tears it down.
# Needs Docker with compose and openssl. Run from anywhere:
#   deploy/compose/smoke.sh

set -eu
here=$(cd "$(dirname "$0")" && pwd)
cd "$here"
compose="docker compose -f compose.yaml"

if [ -e .env ] || [ -e policy.yaml ]; then
	echo "deploy/compose already has a .env or policy.yaml; move them aside first (this test makes its own)" >&2
	exit 1
fi

cleanup() {
	status=$?
	if [ "$status" -ne 0 ]; then
		$compose ps -a || true
		$compose logs --tail 40 platform te-agent replay nats || true
	fi
	$compose down -v >/dev/null 2>&1 || true
	rm -rf .env policy.yaml certs
	exit "$status"
}
trap cleanup EXIT

../dev/gen-dev-config.sh --dataset srv6-labs-5-node --src 2001:db8:aa::/64 --dest 2001:db8:bb::/64
$compose up --build -d

ctl() { $compose run --rm -T ctl "$@"; }
hostctl() { $compose run --rm -T -e DDTE_CTL_TOKEN="$(sed -n 's/^DDTE_HOST_TOKEN=//p' .env)" ctl "$@"; }

echo "== waiting for the platform to hold the dataset"
i=0
until ctl topology show 2>/dev/null | grep -q '^nodes *5$'; do
	i=$((i + 1))
	[ "$i" -lt 60 ] || { echo "the platform never reported 5 nodes" >&2; exit 1; }
	sleep 2
done
ctl topology show

ctl intent-template create low-delay --flex-algo 128
ctl intent-template create avoid-r2 --node-filter '!(node.name in ["r2"])'

# The TE agent reads the registry and the topology on a timer.
ask() {
	intent_template=$1 want=$2
	i=0
	while :; do
		out=$(hostctl path request 2001:db8:bb::2 --intent-template "$intent_template" --source 2001:db8:aa::2 2>/dev/null || true)
		if echo "$out" | grep -q "Outer destination: $want\$"; then
			echo "$intent_template -> $want"
			return 0
		fi
		i=$((i + 1))
		if [ "$i" -ge 30 ]; then
			echo "$intent_template: expected outer destination $want, got:" >&2
			echo "$out" >&2
			return 1
		fi
		sleep 2
	done
}
ask low-delay fc00:1:5::
ask avoid-r2 fc00:0:3:5::
echo "compose smoke test passed"
