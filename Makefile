# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 The DDTE Authors

# Pinned tool versions. CI and contributors run the same ones: `make tools`
# installs them into ./bin, which comes first on PATH for every target below.
BUF_VERSION := v1.76.0
GOLANGCI_LINT_VERSION := v2.16.0

export PATH := $(CURDIR)/bin:$(PATH)

.PHONY: all tools generate vendor-check build test test-integration test-netns lint e2e e2e-lab compose-smoke helm-smoke

all: build

# tools installs the pinned buf and golangci-lint into ./bin.
tools:
	GOBIN=$(CURDIR)/bin go install github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION)
	GOBIN=$(CURDIR)/bin go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

# generate rebuilds the committed Go code in api/gen/go from the protos. The
# protoc plugins are pinned in api/go.mod (api/tools/tools.go) and run through
# go run, so nothing needs installing besides buf and Go.
generate:
	cd api && rm -rf gen/go && buf generate
	cd third_party/cisco-service-layer && rm -rf gen/go && buf generate

# vendor-check confirms the vendored Service Layer protos match their pinned
# upstream commit. It clones upstream, so it needs the network.
vendor-check:
	third_party/cisco-service-layer/verify.sh --upstream

# build builds every binary in cmd/ into ./bin.
build:
	go build -o bin/ ./cmd/...

# test runs the unit tests of both Go modules. They need no network and no
# external service.
test:
	go test -count=1 ./...
	cd api && go test -count=1 ./...

# test-integration runs the tests that need real services: a Postgres (the
# apache/age image, as in CI) and a NATS server with JetStream. Set
# DDTE_TEST_POSTGRES_DSN, for example
# postgres://ddte@127.0.0.1:15432/ddte?sslmode=disable, and DDTE_TEST_NATS_URL,
# for example nats://127.0.0.1:14222 (docker run -p 127.0.0.1:14222:4222
# nats:2.11 -js). Each test works in its own schema and drops it afterwards;
# the platform test also deletes and recreates the goBMP and DDTE_TOPOLOGY
# streams, so point it only at a throwaway NATS. The platform and TE agent
# tests share those streams, so the packages run one at a time (-p 1);
# in parallel one deletes the stream the other is reading.
test-integration:
	go test -p 1 -count=1 -tags integration ./...

# test-netns runs the Linux agent's kernel tests: they program real seg6 routes
# in a network namespace of their own, so they need root and a kernel built
# with CONFIG_IPV6_SEG6_LWTUNNEL (Docker Desktop's is not). The test binary is
# built first, so only it runs under sudo.
test-netns:
	go test -c -tags integration -o bin/agentlinux.test ./internal/agentlinux
	sudo DDTE_TEST_NETNS=1 bin/agentlinux.test -test.run 'Netlink|TheKernel' -test.count=1 -test.v

# e2e-lab deploys the five-router lab with containerlab and runs the traffic
# test against it (Linux only; see lab/README.md). It needs the same
# DDTE_TEST_* services as test-integration.
e2e-lab:
	lab/e2e/run.sh

# compose-smoke builds the images and runs the compose stack's smoke test. It
# needs Docker with compose and openssl.
compose-smoke:
	deploy/compose/smoke.sh
	deploy/compose/smoke-service-layer.sh

# helm-smoke installs the Helm chart in a throwaway kind cluster and asks it for
# two paths. It needs Docker, kind, kubectl and helm.
helm-smoke:
	deploy/helm/check-service-layer.sh
	deploy/helm/smoke.sh

# lint runs golangci-lint on both Go modules, then buf lint. The license header
# check runs as part of `make test`.
lint:
	golangci-lint run ./...
	cd api && golangci-lint run ./... && buf lint
	go run ./lab/tools/protodeps

# e2e runs the lab preflight, which checks that the machine can run the lab at
# all: the kernel forwards uSID and the tools are installed. The traffic test
# itself is e2e-lab; CI runs e2e first, then e2e-lab.
e2e:
	lab/preflight.sh
