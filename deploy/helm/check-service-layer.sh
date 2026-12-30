#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DDTE Authors
#
# Renders the chart without the platform (platform.enabled=false, the TE agent
# fed by routers' Service Layer) and checks what it renders: no platform, NATS,
# platform database, goBMP or replay job; a TE agent with no -platform and a
# registry with none; the routers and the login taken from Secrets; and that
# the chart refuses the settings that cannot work. Needs only helm. Run from
# anywhere:
#   deploy/helm/check-service-layer.sh

set -eu
chart=$(cd "$(dirname "$0")" && pwd)/ddte
fail() { echo "FAIL: $*" >&2; exit 1; }

routers="--set serviceLayer.routers[0].name=r05 --set serviceLayer.routers[0].address=192.0.2.5:57777
	--set serviceLayer.routers[1].name=xr-06 --set serviceLayer.routers[1].address=192.0.2.6:57777
	--set serviceLayer.routers[1].domain=7 --set serviceLayer.routers[1].loginSecret=xr06-login"
# shellcheck disable=SC2086
out=$(helm template t "$chart" --set platform.enabled=false $routers \
	--set serviceLayer.login.existingSecret=routers-login --set serviceLayer.tls.caSecret=routers-ca)

kinds=$(echo "$out" | sed -n 's/^  name: \(t-[a-z-]*\)$/\1/p' | sort -u | tr '\n' ' ')
for gone in platform nats gobmp replay "t-postgres"; do
	case " $kinds " in *" t-$gone "* | *" $gone "*) fail "$gone is rendered with platform.enabled=false: $kinds" ;; esac
done
echo "$out" | grep -q 'name: t-te-agent$' || fail "no TE agent"
echo "$out" | grep -q 'name: t-registry$' || fail "no registry"
echo "$out" | grep -q 'name: t-registry-postgres$' || fail "no registry database"
echo "$out" | grep -q 'ddte-platform\|-platform$\|platform:8443' && fail "something still names the platform"
echo "$out" | grep -q 'DDTE_TE_AGENT_PLATFORM_TOKEN\|DDTE_REGISTRY_PLATFORM_TOKEN' && fail "a platform token is still set"
echo "$out" | grep -q -- '- "r05=192.0.2.5:57777"' || fail "router r05 is not an argument"
echo "$out" | grep -q -- '- "xr-06=192.0.2.6:57777"' || fail "router xr-06 is not an argument"
echo "$out" | grep -q -- '- "xr-06=7"' || fail "the domain override is not an argument"
echo "$out" | grep -q 'name: DDTE_TE_AGENT_SL_USERNAME' || fail "the shared login is not read from its Secret"
echo "$out" | grep -q 'name: DDTE_TE_AGENT_SL_XR_06_PASSWORD' || fail "the router's own login is not read from its Secret"
echo "$out" | grep -q -- '- /sl-tls/ca.crt' || fail "the routers' CA is not used"
# The login is only ever a reference to a Secret.
echo "$out" | grep -A1 'name: DDTE_TE_AGENT_SL_[A-Z0-9_]*\(USERNAME\|PASSWORD\)$' | grep -q 'value:' && fail "a login value is in the rendered chart"
[ "$(echo "$out" | grep -A1 'name: DDTE_TE_AGENT_SL_[A-Z0-9_]*\(USERNAME\|PASSWORD\)$' | grep -c secretKeyRef)" = 4 ] || fail "the logins are not all read from Secrets"

# With the platform, as before, and the platform's stack is there.
full=$(helm template t "$chart")
for want in 't-platform$' 't-nats$' 't-te-agent$'; do
	echo "$full" | grep -q "name: $want" || fail "the default chart lacks $want"
done
echo "$full" | grep -q -- '- -sl-router' && fail "the default chart configures Service Layer routers"

# Refused: no platform and no routers; a login over plaintext.
helm template t "$chart" --set platform.enabled=false >/dev/null 2>&1 && fail "no platform and no routers was accepted"
# shellcheck disable=SC2086
helm template t "$chart" --set platform.enabled=false $routers --set serviceLayer.login.existingSecret=x --set serviceLayer.tls.insecure=true >/dev/null 2>&1 &&
	fail "a login over plaintext was accepted"
echo "helm service layer check passed"
