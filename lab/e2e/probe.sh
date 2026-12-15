#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DSDN Authors
#
# Temporary: tries variants of the seg6local setup in a deployed lab, to find
# the one the kernel accepts. Run by run.sh when the traffic test fails.

c=clab-dsdn-e2e
x() { n=$1; shift; docker exec "$c-$n" "$@" 2>&1; }
ping_a() { x host-a ping -6 -c 2 -W 1 -I 2001:db8:aa::2 2001:db8:bb::2 | grep -E "transmitted" ; }

echo "== kernel"; uname -r; x r5 ip -V
echo "== lookups the way the kernel does them, input side"
x r3 ip -6 route get fc00:0:5:: from 2001:db8:aa::2 iif eth1
x r5 ip -6 route get 2001:db8:bb::2 from 2001:db8:aa::2 iif eth2
x r5 ip -6 route get fc00:1:5:: from 2001:db8:aa::2 iif eth2

echo "== low-delay by hand: one uN, decapsulated at r5"
x host-a ip -6 route replace 2001:db8:bb::/64 encap seg6 mode encap.red segs fc00:1:5:: dev eth1
for v in "End.DT6 table 254 dev lo" "End.DT6 table 254 dev eth2" "End.DX6 nh6 2001:db8:bb::2 dev lo" "End.DX6 nh6 2001:db8:bb::2 dev eth2" "End.DT6 table 254 dev eth3"; do
	x r5 ip -6 route replace fc00:1:5::/48 encap seg6local action $v
	echo "r5: $v -> $(ping_a)"
done
echo "== plain encap (not reduced)"
x host-a ip -6 route replace 2001:db8:bb::/64 encap seg6 mode encap segs fc00:1:5:: dev eth1
x r5 ip -6 route replace fc00:1:5::/48 encap seg6local action End.DT6 table 254 dev lo
echo "encap, DT6 lo -> $(ping_a)"
echo "== r5 counters"; x r5 sh -c "grep -E 'Ip6InNoRoutes|Ip6InDiscards' /proc/net/snmp6"
echo "== host dmesg"; sudo dmesg | tail -15
