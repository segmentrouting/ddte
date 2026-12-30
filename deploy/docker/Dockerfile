# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DDTE Authors
#
# One Dockerfile for every DDTE binary. Build from the repository root:
#
#   docker build -f deploy/docker/Dockerfile --build-arg CMD=ddte-platform -t ddte-platform .
#   docker build -f deploy/docker/Dockerfile --build-arg CMD=ddte-replay --target replay -t ddte-replay .
#   docker build -f deploy/docker/Dockerfile --build-arg DIR=lab/tools --build-arg CMD=slfake --target replay -t slfake .
#
# The image holds one static binary on a distroless base and runs as a
# non-root user. The replay target also carries the datasets under /datasets.
# ddte-agent-linux is a host agent that needs CAP_NET_ADMIN on the host's own
# network namespace; it is built the same way but is not part of the compose or
# Helm stacks.

FROM golang:1.27 AS build
ARG CMD
# DIR is where CMD is: cmd for the binaries, lab/tools for the lab's fake routers.
ARG DIR=cmd
WORKDIR /src
# The main module replaces github.com/segmentrouting/ddte/api with ./api, so
# both go.mod files are needed before the dependencies can be fetched.
COPY go.mod go.sum ./
COPY api/go.mod api/go.sum ./api/
RUN go mod download
COPY . .
RUN test -n "$CMD" && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/app ./${DIR}/${CMD}

FROM gcr.io/distroless/static-debian12:nonroot AS runtime
COPY --from=build /out/app /app
ENTRYPOINT ["/app"]

FROM runtime AS replay
COPY lab/datasets /datasets
