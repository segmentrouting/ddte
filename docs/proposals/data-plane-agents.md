# Proposal: Data-plane agents

Status: not started. Roadmap sub-project 9; target release: v1.1. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

Endpoint agents beyond the Linux reference, starting in v1.1: Cilium SRv6 or eBPF programs through cilium/ebpf, a Kubernetes DaemonSet, and later SONiC or SmartNIC agents. Each declares its real capabilities and programs only what it can.

## Depends on

WP7 as the reference implementation, and the conformance suite (sub-project 10) once it exists.

## Acceptance criteria

The agent declares capabilities that match what it can program, including supported uSID modes and decapsulation behaviors; it passes the conformance suite; it replays installed paths after a restart; traffic follows the computed path in a containerlab test with packet-capture assertions.
