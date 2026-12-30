#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DDTE Authors
#
# Brings up DDTE with no platform (compose.service-layer.yaml): the registry,
# its database and a TE agent fed by two stand-in routers that serve the 7-node
# capture's first dump. Creates the six intent templates of docs/quickstart.md,
# asks for the six paths through ddtectl, and checks the carriers the
# quickstart lists. Checks too that no platform, NATS or goBMP is running.
# Needs Docker with compose and openssl. Run from anywhere:
#   deploy/compose/smoke-service-layer.sh

set -eu
here=$(cd "$(dirname "$0")" && pwd)
cd "$here"
compose="docker compose -f compose.service-layer.yaml --profile fake-routers"
if [ -e .env ] || [ -e policy.yaml ]; then
	echo "deploy/compose already has a .env or policy.yaml; move them aside first (this test makes its own)" >&2
	exit 1
fi

# The stand-ins are on this network and take no login, so plaintext is allowed.
export DDTE_SL_ROUTERS=r05=fake-routers:57777,r06=fake-routers:57778
export DDTE_SL_INSECURE=true
# No router login from an earlier shell may reach the stand-ins.
unset DDTE_TE_AGENT_SL_USERNAME DDTE_TE_AGENT_SL_PASSWORD

cleanup() {
	status=$?
	if [ "$status" -ne 0 ]; then
		$compose --profile tools ps -a || true
		$compose logs --tail 40 registry registry-postgres te-agent fake-routers || true
	fi
	$compose --profile tools down -v >/dev/null 2>&1 || true
	rm -rf .env policy.yaml certs
	exit "$status"
}
trap cleanup EXIT

../dev/gen-dev-config.sh
$compose up --build -d
$compose --profile tools build ctl

ctl() { $compose run --rm -T ctl "$@"; }
endpointctl() { $compose run --rm -T ctl "$@" --tls-cert /certs/endpoint-client.pem --tls-key /certs/endpoint-client.key; }

echo "== the registry is up"
i=0
until ctl intent-template list >/dev/null 2>&1; do
	i=$((i + 1))
	[ "$i" -lt 30 ] || { echo "the registry never answered" >&2; exit 1; }
	sleep 2
done

ctl intent-template create plain
ctl intent-template create low-delay --cost 'link.delay_us'
ctl intent-template create flex-128 --flex-algo 128
ctl intent-template create avoid-r05 --node-filter '!(node.name in ["r05"])'
ctl intent-template create flex-129 --flex-algo 129
ctl intent-template create avoid-r06 --node-filter '!(node.name in ["r06"])'

ask() {
	intent_template=$1 want=$2
	i=0
	while :; do
		out=$(endpointctl path request fc00:0:107:1::2 --intent-template "$intent_template" --source fc00:0:101:1::2 2>/dev/null || true)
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
ask plain fc00:0:7::
ask low-delay fc00:0:3:7::
ask flex-128 fc00:1:7::
ask avoid-r05 fc00:0:2:7::
ask flex-129 fc00:2:7::
ask avoid-r06 fc00:0:4:7::

echo "== no platform, bus or database of the platform's"
running=$($compose ps --services --status running | sort | tr '\n' ' ')
case $running in
*platform* | *nats* | *gobmp* | *" postgres "* | "postgres "*) echo "unexpected services running: $running" >&2; exit 1 ;;
esac
echo "running: $running"
echo "compose service layer smoke test passed"
