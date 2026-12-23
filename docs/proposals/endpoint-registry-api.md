# Proposal: v1.0 endpoint and registry API

Status: scope only. Roadmap sub-project 19; target release: v1.0, first. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

The API changes v1.0 needs, written as a proposal before any registry code: the Endpoint API additions for guaranteed bandwidth, association groups, weighted segment lists, colors mapped to intent templates and binding-SID delivery; the `ddte-registry` API, with the bandwidth registry (a request lists bandwidth per link and priority, a refusal names the links that lack capacity, and available bandwidth per link and priority is pushed to agents by subscription), the group registry (it designates one TE agent per association group and lets other agents relay to it), and the intent templates and color map served to every TE agent. Scheduled and admit-only requests are covered, as `docs/design/registry.md` requires. The registry's API is part of DDTE and never goes through the platform. The proposal follows the design documents; where they leave a choice open, including where the registry learns each link's reservable capacity (an open question in `docs/design/registry.md`), it lists the options for the maintainer and does not decide.

## Depends on

The HLD and `docs/design/apis.md`, `docs/design/registry.md` and `docs/design/apps.md`. The current `v1alpha1` protos.

## Acceptance criteria

The proposal is reviewed and merged, then the `api/` change (passing `buf lint` and `buf breaking`, noted in `api/CHANGELOG.md` where breaking), before any code for sub-projects 20 and 21 that uses it.
