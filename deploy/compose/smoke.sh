#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DDTE Authors
#
# Brings the compose stack up with the 5-node dataset, asks it for the two paths
# the lab test uses through ddtectl, checks the carriers, makes reservations
# against the registry (which has its own Postgres: it reserves, refuses,
# preempts and releases), then starts goBMP over
# mutual TLS without replay, checks NATS's access rules (a client without a
# certificate is refused, goBMP may publish only under gobmp.>), and tears it
# down.
# Needs Docker with compose, openssl and Go. Run from anywhere:
#   deploy/compose/smoke.sh

set -eu
here=$(cd "$(dirname "$0")" && pwd)
cd "$here"
compose="docker compose -f compose.yaml"
if [ -e .env ] || [ -e policy.yaml ]; then
	echo "deploy/compose already has a .env or policy.yaml; move them aside first (this test makes its own)" >&2
	exit 1
fi

# goBMP's BMP port is published on the host; a port nothing else uses keeps the
# test from colliding with a local listener (macOS uses 5000 for AirPlay).
export DDTE_BMP_PORT=${DDTE_BMP_PORT:-15000}
# The profile that includes goBMP, so cleaning up removes it too.
live="$compose --profile live"

cleanup() {
	status=$?
	if [ "$status" -ne 0 ]; then
		$live ps -a || true
		$live logs --tail 40 platform registry registry-postgres te-agent replay nats gobmp || true
	fi
	$live down -v >/dev/null 2>&1 || true
	rm -rf .env policy.yaml certs
	exit "$status"
}
trap cleanup EXIT

../dev/gen-dev-config.sh --dataset srv6-labs-5-node --src 2001:db8:aa::/64 --dest 2001:db8:bb::/64 \
	--intent-templates plain,low-delay,avoid-r2
$compose up --build -d
# ddtectl is in the tools profile, which up does not build; a stale image from an
# earlier run would talk to the wrong service.
$compose --profile tools build ctl

ctl() { $compose run --rm -T ctl "$@"; }
# An endpoint asks the TE agent with its own certificate, whose identity the policy
# maps to the lab-endpoint principal.
endpointctl() { $compose run --rm -T ctl "$@" --tls-cert /certs/endpoint-client.pem --tls-key /certs/endpoint-client.key; }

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

# The TE agent watches the registry and reads the topology on a timer.
ask() {
	intent_template=$1 want=$2
	i=0
	while :; do
		out=$(endpointctl path request 2001:db8:bb::2 --intent-template "$intent_template" --source 2001:db8:aa::2 2>/dev/null || true)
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

# The registry keeps its state in its own plain Postgres, and a TE agent's
# client reserves and refuses against it with the agent's certificate.
echo "== registry on its own database"
[ "$($compose exec -T registry-postgres psql -U ddte -d ddte -tAc "select count(*) from information_schema.tables where table_name = 'reservations'")" = 1 ] ||
	{ echo "the registry's tables are not in its own database" >&2; exit 1; }
[ "$($compose exec -T postgres psql -U ddte -d ddte -tAc "select count(*) from information_schema.tables where table_name = 'reservations'")" = 0 ] ||
	{ echo "the platform's database holds registry tables" >&2; exit 1; }
(cd ../.. && go run ./lab/tools/registrysmoke -addr 127.0.0.1:8445 -ca deploy/compose/certs/ca.pem \
	-cert deploy/compose/certs/agent-client.pem -key deploy/compose/certs/agent-client.key)

# goBMP connects to NATS over mutual TLS with its own certificate. The replay
# collector creates the goBMP stream with a subject goBMP cannot extend, and
# goBMP is used instead of replay, so this part starts again without it: the
# platform creates the stream, and goBMP adds its own subject to it.
echo "== goBMP over mutual TLS"
$live down -v >/dev/null
$live up -d nats postgres platform gobmp
i=0
until $live logs gobmp 2>&1 | grep -q 'NATS publisher has been successfully initialized'; do
	i=$((i + 1))
	[ "$i" -lt 30 ] || { echo "goBMP never connected to NATS" >&2; exit 1; }
	sleep 2
done
[ "$($live ps gobmp --format '{{.State}}')" = running ] || { echo "goBMP is not running" >&2; exit 1; }
natscheck() { (cd ../.. && go run ./lab/tools/natscheck -url tls://127.0.0.1:4222 -ca deploy/compose/certs/ca.pem "$@"); }
natscheck -check no-certificate
natscheck -cert deploy/compose/certs/client.pem -key deploy/compose/certs/client.key \
	-gobmp-cert deploy/compose/certs/gobmp.pem -gobmp-key deploy/compose/certs/gobmp.key \
	-stream-subject gobmp.raw -check gobmp
echo "compose smoke test passed"
