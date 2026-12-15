# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DSDN Authors
#
# The image of every node in the end-to-end lab: a Linux userland with iproute2
# (which must understand the next-csid flavor), tcpdump for the captures, and
# ping. The kernel comes from the host, so the routers' behavior is the host's
# kernel; lab/preflight.sh checks it.
FROM ubuntu:24.04
RUN apt-get update \
 && apt-get install -y --no-install-recommends iproute2 tcpdump iputils-ping procps ca-certificates \
 && rm -rf /var/lib/apt/lists/*
