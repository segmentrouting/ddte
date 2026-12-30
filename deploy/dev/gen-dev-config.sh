#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DDTE Authors
#
# Makes the dev-mode secrets and policy for the compose stack, so none are ever
# committed: random tokens, a random database password, a policy file that
# holds only the tokens' SHA-256 hashes, and a throwaway CA with a server
# certificate and two client certificates for NATS: one shared by the DDTE
# components and one for goBMP, which NATS limits to publishing under gobmp.>
# (deploy/compose/nats.conf). The same CA issues the DDTE certificates, whose
# identities are SPIFFE-form URI names that the policy maps to principals:
# registry.pem (the registry's server certificate), agent-server.pem (the TE
# agent's server certificate for the Endpoint API), agent-client.pem
# (spiffe://ddte.dev/te-agent/dev-agent, the agent role), operator-client.pem
# (spiffe://ddte.dev/operator/dev-operator, the operator role) and
# endpoint-client.pem (spiffe://ddte.dev/endpoint/lab-endpoint, an endpoint). The NATS client
# certificate has no such name, so the registry refuses it. Output goes to
# deploy/compose/.env, policy.yaml and certs/, all ignored by git. Needs
# openssl. Dev mode is for the lab.
#
# Usage: deploy/dev/gen-dev-config.sh [options]
#   --dataset NAME      dataset the replay service publishes (default ddte-7-node)
#   --src PREFIX        source prefix the endpoint principal may use (default fc00::/16)
#   --dest PREFIX       destination prefix it may ask for (default fc00::/16)
#   --intent-templates A,B,C    intent templates it may use (default plain,low-delay,flex-128,avoid-r05,flex-129,avoid-r06)
#   --force             overwrite an existing .env and policy.yaml

set -eu

dataset=ddte-7-node
src=fc00::/16
dest=fc00::/16
intent_templates=plain,low-delay,flex-128,avoid-r05,flex-129,avoid-r06
force=0
while [ $# -gt 0 ]; do
	case $1 in
	--dataset) dataset=$2; shift 2 ;;
	--src) src=$2; shift 2 ;;
	--dest) dest=$2; shift 2 ;;
	--intent-templates) intent_templates=$2; shift 2 ;;
	--force) force=1; shift ;;
	-h | --help) sed -n '2,/^$/p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
	*) echo "unknown option $1" >&2; exit 2 ;;
	esac
done

here=$(cd "$(dirname "$0")" && pwd)
out="$here/../compose"
if [ "$force" -eq 0 ] && { [ -e "$out/.env" ] || [ -e "$out/policy.yaml" ]; }; then
	echo "$out/.env or policy.yaml exists; pass --force to replace them (running containers keep the old tokens until restarted)" >&2
	exit 1
fi
if ! command -v openssl >/dev/null 2>&1; then
	echo "openssl is needed to make the NATS certificates" >&2
	exit 1
fi
if [ ! -d "$here/../../lab/datasets/$dataset/gobmp" ]; then
	echo "no dataset $dataset under lab/datasets" >&2
	exit 1
fi

rand() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }
sha() { printf '%s' "$1" | if command -v sha256sum >/dev/null 2>&1; then sha256sum; else shasum -a 256; fi | cut -d' ' -f1; }

ops=$(rand)
endpoint=$(rand)
pg=$(rand)
regpg=$(rand)

# NATS certificates. The containers run as other users, so the files must be
# world-readable; they are throwaway lab keys in an ignored directory.
certs="$out/certs"
rm -rf "$certs"
mkdir -p "$certs"
(
	cd "$certs"
	openssl ecparam -name prime256v1 -genkey -noout -out ca.key
	openssl req -x509 -new -key ca.key -sha256 -days 30 -subj "/CN=ddte-dev-ca" -out ca.pem
	for who in server client gobmp; do
		openssl ecparam -name prime256v1 -genkey -noout -out "$who.key"
		openssl req -new -key "$who.key" -subj "/CN=ddte-dev-$who" -out "$who.csr"
	done
	printf 'subjectAltName=DNS:nats,DNS:localhost,IP:127.0.0.1\nextendedKeyUsage=serverAuth\n' >server.ext
	printf 'extendedKeyUsage=clientAuth\n' >client.ext
	openssl x509 -req -in server.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 30 -sha256 -extfile server.ext -out server.pem 2>/dev/null
	openssl x509 -req -in client.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 30 -sha256 -extfile client.ext -out client.pem 2>/dev/null
	openssl x509 -req -in gobmp.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 30 -sha256 -extfile client.ext -out gobmp.pem 2>/dev/null

	# The DDTE certificates. A client's identity is its URI name.
	printf 'subjectAltName=DNS:registry,DNS:localhost,IP:127.0.0.1\nextendedKeyUsage=serverAuth\n' >registry.ext
	printf 'subjectAltName=URI:spiffe://ddte.dev/te-agent/dev-agent\nextendedKeyUsage=clientAuth\n' >agent-client.ext
	printf 'subjectAltName=URI:spiffe://ddte.dev/operator/dev-operator\nextendedKeyUsage=clientAuth\n' >operator-client.ext
	printf 'subjectAltName=DNS:te-agent,DNS:localhost,IP:127.0.0.1\nextendedKeyUsage=serverAuth\n' >agent-server.ext
	printf 'subjectAltName=URI:spiffe://ddte.dev/endpoint/lab-endpoint\nextendedKeyUsage=clientAuth\n' >endpoint-client.ext
	for who in registry agent-server agent-client operator-client endpoint-client; do
		openssl ecparam -name prime256v1 -genkey -noout -out "$who.key"
		openssl req -new -key "$who.key" -subj "/CN=ddte-dev-$who" -out "$who.csr"
		openssl x509 -req -in "$who.csr" -CA ca.pem -CAkey ca.key -CAcreateserial -days 30 -sha256 -extfile "$who.ext" -out "$who.pem" 2>/dev/null
	done
	rm -f ca.key ca.srl *.csr *.ext
	chmod 755 .
	chmod 644 ./*
)

umask 077
cat >"$out/.env" <<ENV
# Generated by deploy/dev/gen-dev-config.sh. Never commit this file.
DDTE_DATASET=$dataset
DDTE_OPS_TOKEN=$ops
DDTE_ENDPOINT_TOKEN=$endpoint
DDTE_PG_PASSWORD=$pg
DDTE_REGISTRY_PG_PASSWORD=$regpg
ENV

{
	echo "# Generated by deploy/dev/gen-dev-config.sh. Holds token hashes, not tokens."
	echo "version: 1"
	echo "principals:"
	echo "  - id: ops"
	echo "    token_sha256: \"$(sha "$ops")\""
	echo "    tenant: platform"
	echo "    tier: operator_managed"
	echo "    operator: true"
	echo "    certificates:"
	echo "      - san_uri: spiffe://ddte.dev/operator/dev-operator"
	echo "  - id: dev-agent"
	echo "    tenant: platform"
	echo "    tier: operator_managed"
	echo "    agent: true"
	echo "    certificates:"
	echo "      - san_uri: spiffe://ddte.dev/te-agent/dev-agent"
	echo "  - id: lab-endpoint"
	echo "    token_sha256: \"$(sha "$endpoint")\""
	echo "    certificates:"
	echo "      - san_uri: spiffe://ddte.dev/endpoint/lab-endpoint"
	echo "    tenant: lab"
	echo "    tier: operator_managed"
	echo "    allowed_intent_templates: [$(echo "$intent_templates" | sed 's/,/, /g')]"
	echo "    allowed_destination_prefixes: [\"$dest\"]"
	echo "    allowed_source_prefixes: [\"$src\"]"
} >"$out/policy.yaml"
# The containers run as another user than the one running this script, and the
# policy holds only hashes, so it may be world-readable. .env stays private.
chmod 644 "$out/policy.yaml"

echo "wrote $out/.env and $out/policy.yaml for dataset $dataset"
echo "operator token (for ddtectl topology and attribute): DDTE_OPS_TOKEN in .env"
echo "operator certificate (for ddtectl intent-template and color, which go to the registry): certs/operator-client.pem, with certs/ca.pem"
echo "endpoint certificate (for ddtectl path request and ddte-agent-linux): certs/endpoint-client.pem, with certs/ca.pem"
echo "endpoint token (dev mode only, for a plaintext Endpoint API): DDTE_ENDPOINT_TOKEN in .env"
