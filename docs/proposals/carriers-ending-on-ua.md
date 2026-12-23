# Proposal: carriers that end on a uA

Status: not started. Roadmap sub-project 18; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup. It was exit item 8 of the v0.1 checklist.

## Scope

Rule 9 of the v0.1 brief lets a carrier end with a uA, the owning node decapsulating. That holds on IOS XR (behavior 57). Linux End.X with NEXT-C-SID does not appear to support decapsulation, and the end-to-end lab never exercises a uA. The encoder has to know, per node, whether the advertised behavior decapsulates, instead of assuming it.

## Depends on

The encoder (`pkg/` encoders) and the Linux lab (`lab/e2e`). The behavior comes from the SID's endpoint behavior in the topology.

## Acceptance criteria

The encoder ends a carrier on a uA only when the owning node advertises a behavior that decapsulates, and adds the egress uN otherwise. The Linux lab has a TE scenario that needs a uA, with packet capture assertions.
