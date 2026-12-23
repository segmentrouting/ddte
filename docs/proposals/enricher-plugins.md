# Proposal: Enricher plugins

Status: scope only. Roadmap sub-project 5; target release: v1.0. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

This is a platform sub-project; DDTE uses enriched operator attributes only when the platform is deployed. Out-of-process gRPC plugins that attach operator attributes from outside systems. First examples: country and sovereignty zone from an inventory system such as NetBox, carbon intensity per site from a public API, and a static cost table. The plugin interface and its trust handling (enrichers are untrusted) are part of the work.

## Depends on

WP5. A short proposal defines the plugin interface before the first plugin.

## Acceptance criteria

The plugin interface is defined in `api/` and reviewed; each plugin registers its attributes, writes values with provenance and handles its source being unavailable without stale values outliving their TTL; a TE scenario that filters on a plugin-supplied attribute gives the expected path; plugin failures cannot block topology updates.
