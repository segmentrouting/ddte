#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DSDN Authors
#
# Builds the lab image and the Linux agent, deploys the lab with containerlab,
# runs the end-to-end traffic test against it, and destroys the lab. On failure
# it prints what each node saw before it tears down.
#
# Needs: Docker, containerlab, a Go toolchain, passwordless sudo (containerlab
# needs root), and DSDN_TEST_POSTGRES_DSN and DSDN_TEST_NATS_URL for a
# throwaway Postgres and NATS. Run lab/preflight.sh first. See lab/README.md.

set -eu

root=$(cd "$(dirname "$0")/../.." && pwd)
cd "$root"

topology=lab/e2e/topology.yaml
nodes="r1 r2 r3 r4 r5 host-a host-b"

mkdir -p bin
echo "== building the Linux agent and the lab image"
GOOS=linux GOARCH="$(go env GOARCH)" CGO_ENABLED=0 go build -o bin/dsdn-agent-linux-lab ./cmd/dsdn-agent-linux
docker build -q -t dsdn-lab-node:latest lab/e2e

diagnose() {
	for n in $nodes; do
		echo "== $n"
		docker exec "clab-dsdn-e2e-$n" sh -c 'ip -6 addr show scope global; ip -6 route; sysctl net.ipv6.conf.all.forwarding net.ipv6.conf.all.seg6_enabled' 2>&1 || true
	done
	echo "== probe"
	lab/e2e/probe.sh || true
	echo "== host-a agent log"
	docker exec clab-dsdn-e2e-host-a cat /agent.log 2>&1 || true
}

status=0
cleanup() {
	[ "$status" -eq 0 ] || diagnose
	sudo containerlab destroy -t "$topology" --cleanup >/dev/null 2>&1 || true
}
trap 'cleanup' EXIT

echo "== deploying the lab"
sudo containerlab deploy -t "$topology" --reconfigure

echo "== running the traffic test"
DSDN_E2E_AGENT_BIN="$root/bin/dsdn-agent-linux-lab" go test -count=1 -timeout 8m -v -tags e2e ./lab/e2e || status=$?
exit "$status"
