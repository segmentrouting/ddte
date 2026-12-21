#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DDTE Authors
#
# Builds the images, makes a throwaway kind cluster, installs the chart with the
# 5-node dataset, asks for the two lab paths through ddtectl, and deletes the
# cluster. Needs Docker, kind, kubectl and helm. Run from anywhere:
#   deploy/helm/smoke.sh

set -eu
root=$(cd "$(dirname "$0")/../.." && pwd)
cd "$root"

cluster=ddte-smoke
ns=ddte
rel=ddte

if kind get clusters 2>/dev/null | grep -qx "$cluster"; then
	echo "a kind cluster named $cluster already exists; delete it first (kind delete cluster --name $cluster)" >&2
	exit 1
fi

cleanup() {
	status=$?
	if [ "$status" -ne 0 ]; then
		kubectl -n "$ns" get pods -o wide || true
		kubectl -n "$ns" describe pods | tail -60 || true
		for d in platform te-agent; do
			echo "== $d"; kubectl -n "$ns" logs "deploy/$rel-$d" --tail 30 || true
		done
		echo "== replay"; kubectl -n "$ns" logs -l app.kubernetes.io/name=replay --tail 20 || true
	fi
	kind delete cluster --name "$cluster" >/dev/null 2>&1 || true
	exit "$status"
}
trap cleanup EXIT

echo "== building the images"
for cmd in ddte-platform ddte-te-agent ddtectl; do
	docker build -q -f deploy/docker/Dockerfile --build-arg CMD="$cmd" -t "ddte/${cmd#ddte-}:dev" .
done
docker build -q -f deploy/docker/Dockerfile --build-arg CMD=ddte-replay --target replay -t ddte/replay:dev .
# The platform image is tagged ddte/platform:dev by the loop above, the WAN TE
# agent ddte/te-agent:dev, the CLI ddte/ddtectl:dev, retagged to what the notes use.
docker tag ddte/ddtectl:dev ddte/ctl:dev

echo "== creating the cluster"
kind create cluster --name "$cluster" --wait 120s
kind load docker-image --name "$cluster" ddte/platform:dev ddte/te-agent:dev ddte/replay:dev ddte/ctl:dev

echo "== installing the chart"
helm upgrade --install "$rel" deploy/helm/ddte --namespace "$ns" --create-namespace --wait --timeout 5m \
	--set dataset=srv6-labs-5-node \
	--set 'policy.host.sourcePrefixes={2001:db8:aa::/64}' \
	--set 'policy.host.destinationPrefixes={2001:db8:bb::/64}'

secret() { kubectl -n "$ns" get secret "$rel-tokens" -o jsonpath="{.data.$1}" | base64 -d; }
ops=$(secret operator-token)
host=$(secret host-token)

# ddtectl runs in the cluster as a one-off pod, so no port-forward is needed.
ctl() {
	token=$1
	shift
	kubectl -n "$ns" run "ctl-$$-$(date +%s%N | tail -c 6)" --rm -i --quiet --restart=Never \
		--image=ddte/ctl:dev --image-pull-policy=Never \
		--env=DDTE_CTL_PLATFORM="$rel-platform:8443" --env=DDTE_CTL_AGENT="$rel-te-agent:8444" \
		--env=DDTE_CTL_ALLOW_NON_LOOPBACK=true --env=DDTE_CTL_TOKEN="$token" -- "$@"
}

echo "== waiting for the platform to hold the dataset"
i=0
until ctl "$ops" topology show 2>/dev/null | grep -q '^nodes *5$'; do
	i=$((i + 1))
	[ "$i" -lt 60 ] || { echo "the platform never reported 5 nodes" >&2; exit 1; }
	sleep 2
done
ctl "$ops" topology show

ctl "$ops" intent-template create low-delay --flex-algo 128
ctl "$ops" intent-template create avoid-r2 --node-filter '!(node.name in ["r2"])'

ask() {
	intent_template=$1 want=$2
	i=0
	while :; do
		out=$(ctl "$host" path request 2001:db8:bb::2 --intent-template "$intent_template" --source 2001:db8:aa::2 2>/dev/null || true)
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

# A second install of the same release keeps its secrets: the tokens still work.
helm upgrade "$rel" deploy/helm/ddte --namespace "$ns" --wait --timeout 5m --reuse-values
[ "$(secret operator-token)" = "$ops" ] || { echo "an upgrade changed the operator token" >&2; exit 1; }
echo "helm smoke test passed"
