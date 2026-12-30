#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DDTE Authors
#
# Builds the images, makes a throwaway kind cluster, installs the chart with
# goBMP on (mutual TLS to NATS) and then the 5-node dataset, checks NATS's
# access rules (a client without a certificate is refused, goBMP may publish
# only under gobmp.>), asks for the two lab paths through ddtectl, and deletes
# the cluster. Needs Docker, kind, kubectl, helm and Go. Run from anywhere:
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

work=$(mktemp -d)
pf=""
cleanup() {
	status=$?
	if [ "$status" -ne 0 ]; then
		# NATS and the port forward are the two things natscheck depends on.
		echo "== port forward (still running: $([ -n "$pf" ] && kill -0 "$pf" 2>/dev/null && echo yes || echo no))"
		cat "$work/pf.log" 2>/dev/null || true
		echo "== nats"; kubectl -n "$ns" logs "statefulset/$rel-nats" --tail 40 || true
	fi
	[ -z "$pf" ] || kill "$pf" 2>/dev/null || true
	rm -rf "$work"
	if [ "$status" -ne 0 ]; then
		kubectl -n "$ns" get pods -o wide || true
		kubectl -n "$ns" describe pods | tail -60 || true
		for d in platform te-agent gobmp; do
			echo "== $d"; kubectl -n "$ns" logs "deploy/$rel-$d" --tail 30 || true
		done
		echo "== replay"; kubectl -n "$ns" logs -l app.kubernetes.io/name=replay --tail 20 || true
	fi
	kind delete cluster --name "$cluster" >/dev/null 2>&1 || true
	exit "$status"
}
trap cleanup EXIT

echo "== building the images"
for cmd in ddte-platform ddte-registry ddte-te-agent ddtectl; do
	docker build -q -f deploy/docker/Dockerfile --build-arg CMD="$cmd" -t "ddte/${cmd#ddte-}:dev" .
done
docker build -q -f deploy/docker/Dockerfile --build-arg CMD=ddte-replay --target replay -t ddte/replay:dev .
# The platform image is tagged ddte/platform:dev by the loop above, the WAN TE
# agent ddte/te-agent:dev, the CLI ddte/ddtectl:dev, retagged to what the notes use.
docker tag ddte/ddtectl:dev ddte/ctl:dev

echo "== creating the cluster"
kind create cluster --name "$cluster" --wait 120s
kind load docker-image --name "$cluster" ddte/platform:dev ddte/registry:dev ddte/te-agent:dev ddte/replay:dev ddte/ctl:dev

# goBMP is used instead of the replay job: the replay job creates the goBMP
# stream with a subject goBMP cannot extend, and goBMP then fails. So the chart
# goes in with goBMP only, and the dataset is published after the checks below;
# by then the platform has created the stream and goBMP has added its subject.
echo "== installing the chart with goBMP"
helm upgrade --install "$rel" deploy/helm/ddte --namespace "$ns" --create-namespace --wait --timeout 5m \
	--set dataset=srv6-labs-5-node \
	--set gobmp.enabled=true --set replay.enabled=false \
	--set 'policy.endpoint.sourcePrefixes={2001:db8:aa::/64}' \
	--set 'policy.endpoint.destinationPrefixes={2001:db8:bb::/64}'

secret() { kubectl -n "$ns" get secret "$rel-tokens" -o jsonpath="{.data.$1}" | base64 -d; }
ops=$(secret operator-token)
endpoint=$(secret endpoint-token)

# ddtectl runs in the cluster as a one-off pod, so no port-forward is needed.
ctl() {
	token=$1
	# The secret that holds the certificate ddtectl presents: the operator's for
	# the registry, the endpoint's for a path request to the TE agent.
	tlssecret=$2
	shift 2
	pod="ctl-$$-$(date +%s%N | tail -c 6)"
	# The registry and the TE agent serve mTLS only, so a certificate is mounted
	# from its secret. A volume cannot be added with kubectl run's flags, so the whole
	# container is given in --overrides (the container is named for the pod).
	args=""
	for a in "$@"; do
		esc=$(printf '%s' "$a" | sed 's/\\/\\\\/g; s/"/\\"/g')
		args="$args${args:+,}\"$esc\""
	done
	kv() { printf '{"name":"%s","value":"%s"},' "$1" "$2"; }
	envs="$(kv DDTE_CTL_PLATFORM "$rel-platform:8443")$(kv DDTE_CTL_REGISTRY "$rel-registry:8445")$(kv DDTE_CTL_AGENT "$rel-te-agent:8444")"
	envs="$envs$(kv DDTE_CTL_TLS_CA /tls/ca.crt)$(kv DDTE_CTL_TLS_CERT /tls/tls.crt)$(kv DDTE_CTL_TLS_KEY /tls/tls.key)"
	envs="$envs$(kv DDTE_CTL_ALLOW_NON_LOOPBACK true)$(kv DDTE_CTL_TOKEN "$token")"
	kubectl -n "$ns" run "$pod" --rm -i --quiet --restart=Never --image=ddte/ctl:dev --image-pull-policy=Never \
		--overrides="{\"spec\":{\"containers\":[{\"name\":\"$pod\",\"image\":\"ddte/ctl:dev\",\"imagePullPolicy\":\"Never\",\"stdin\":true,\"args\":[$args],\"env\":[${envs%,}],\"volumeMounts\":[{\"name\":\"tls\",\"mountPath\":\"/tls\",\"readOnly\":true}]}],\"volumes\":[{\"name\":\"tls\",\"secret\":{\"secretName\":\"$tlssecret\"}}]}}"
}

echo "== NATS access rules"
i=0
until kubectl -n "$ns" logs "deploy/$rel-gobmp" 2>&1 | grep -q 'NATS publisher has been successfully initialized'; do
	i=$((i + 1))
	[ "$i" -lt 30 ] || { echo "goBMP never connected to NATS" >&2; exit 1; }
	sleep 2
done
# The certificates are in the chart's secrets; NATS is reached through a port
# forward, and its certificate names localhost.
cert() { kubectl -n "$ns" get secret "$1" -o jsonpath="{.data.$2}" | base64 -d >"$work/$3"; }
cert "$rel-nats-tls" 'ca\.crt' ca.pem
cert "$rel-nats-tls" 'tls\.crt' client.pem
cert "$rel-nats-tls" 'tls\.key' client.key
cert "$rel-gobmp-tls" 'tls\.crt' gobmp.pem
cert "$rel-gobmp-tls" 'tls\.key' gobmp.key
# kubectl port-forward ends when a connection through it fails ("lost connection
# to pod"), and the no-certificate check ends that way on purpose. So each check
# gets its own forward, started and stopped around it, and the script waits for
# the "Forwarding from" line, not for a probe connection that would use it up.
natscheck() {
	: >"$work/pf.log"
	kubectl -n "$ns" port-forward "svc/$rel-nats" 24222:4222 >"$work/pf.log" 2>&1 &
	pf=$!
	i=0
	until grep -q 'Forwarding from 127.0.0.1:24222' "$work/pf.log"; do
		i=$((i + 1))
		[ "$i" -lt 30 ] || { echo "the port forward to NATS never opened" >&2; return 1; }
		sleep 1
	done
	rc=0
	go run ./lab/tools/natscheck -url tls://127.0.0.1:24222 -ca "$work/ca.pem" "$@" || rc=$?
	kill "$pf" 2>/dev/null || true
	wait "$pf" 2>/dev/null || true
	pf=""
	return "$rc"
}
natscheck -check no-certificate
natscheck -cert "$work/client.pem" -key "$work/client.key" -gobmp-cert "$work/gobmp.pem" -gobmp-key "$work/gobmp.key" \
	-stream-subject gobmp.raw -check gobmp

echo "== publishing the dataset"
helm upgrade "$rel" deploy/helm/ddte --namespace "$ns" --wait --timeout 5m --reuse-values --set replay.enabled=true

echo "== waiting for the platform to hold the dataset"
i=0
until ctl "$ops" "$rel-operator-tls" topology show 2>/dev/null | grep -q '^nodes *5$'; do
	i=$((i + 1))
	[ "$i" -lt 60 ] || { echo "the platform never reported 5 nodes" >&2; exit 1; }
	sleep 2
done
ctl "$ops" "$rel-operator-tls" topology show

ctl "$ops" "$rel-operator-tls" intent-template create low-delay --flex-algo 128
ctl "$ops" "$rel-operator-tls" intent-template create avoid-r2 --node-filter '!(node.name in ["r2"])'

ask() {
	intent_template=$1 want=$2
	i=0
	while :; do
		out=$(ctl "$endpoint" "$rel-endpoint-tls" path request 2001:db8:bb::2 --intent-template "$intent_template" --source 2001:db8:aa::2 2>/dev/null || true)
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
# client reserves, refuses, preempts and releases against it.
echo "== registry on its own database"
tables() { kubectl -n "$ns" exec "statefulset/$rel-$1" -- psql -U ddte -d ddte -tAc "select count(*) from information_schema.tables where table_name = 'reservations'"; }
[ "$(tables registry-postgres)" = 1 ] || { echo "the registry's tables are not in its own database" >&2; exit 1; }
[ "$(tables postgres)" = 0 ] || { echo "the platform's database holds registry tables" >&2; exit 1; }
cert "$rel-agent-tls" 'ca\.crt' agent-ca.pem
cert "$rel-agent-tls" 'tls\.crt' agent.pem
cert "$rel-agent-tls" 'tls\.key' agent.key
: >"$work/pf.log"
kubectl -n "$ns" port-forward "svc/$rel-registry" 28445:8445 >"$work/pf.log" 2>&1 &
pf=$!
i=0
until grep -q 'Forwarding from 127.0.0.1:28445' "$work/pf.log"; do
	i=$((i + 1))
	[ "$i" -lt 30 ] || { echo "the port forward to the registry never opened" >&2; exit 1; }
	sleep 1
done
go run ./lab/tools/registrysmoke -addr 127.0.0.1:28445 -ca "$work/agent-ca.pem" -cert "$work/agent.pem" -key "$work/agent.key"
kill "$pf" 2>/dev/null || true
wait "$pf" 2>/dev/null || true
pf=""

# Another upgrade of the same release keeps its secrets: the tokens still work.
helm upgrade "$rel" deploy/helm/ddte --namespace "$ns" --wait --timeout 5m --reuse-values
[ "$(secret operator-token)" = "$ops" ] || { echo "an upgrade changed the operator token" >&2; exit 1; }
echo "helm smoke test passed"
