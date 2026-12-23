# Proposal: v1.0 endpoint and registry API

Status: scope only. Roadmap sub-project 19; target release: v1.0, first. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

The API changes v1.0 needs, written as a proposal before any registry code: the Endpoint API additions for guaranteed bandwidth, group requests (association groups), weighted segment lists, colors mapped to intent templates and binding-SID delivery; the bandwidth registry API, in which a request lists bandwidth per link and priority and a refusal names the links that lack capacity; and the group registry API, which designates one TE agent per association group and lets other agents relay to it. Scheduled and admit-only requests are covered, as `docs/design/platform-services.md` requires. The proposal follows the design documents; where they leave a choice open, it lists the choice for the maintainer.

## Depends on

The HLD and `docs/design/apis.md`, `docs/design/platform-services.md` and `docs/design/apps.md`. The current `v1alpha1` protos.

## Acceptance criteria

The proposal is reviewed and merged, then the `api/` change (passing `buf lint` and `buf breaking`, noted in `api/CHANGELOG.md` where breaking), before any code for sub-projects 20 and 21 that uses it.
