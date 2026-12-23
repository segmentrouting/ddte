# Proposal: Documentation site

Status: not started. Roadmap sub-project 14; target release: Not scheduled. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

A public documentation site: concepts (platform, apps, the Endpoint API, the SRv6 encoding rules), tutorials (run the replay lab, make a first path request, write an enricher), and API reference generated from the protos.

## Depends on

The protos and the HLD.

## Acceptance criteria

The site builds in CI from `docs/` and the protos; every tutorial runs as written against the current main branch and is tested in CI; the API reference regenerates on every API change; nothing in it comes from confidential material.
