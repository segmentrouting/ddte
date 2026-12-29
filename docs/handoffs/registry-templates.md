# Roadmap 20, package 5 handoff: intent templates and the color map

`ddte-registry` serves `IntentTemplateService`: templates, the color map and `WatchTemplates`. The platform no longer serves it. The TE agent takes templates and colors from the registry. Auth is still dev mode (package 6); template and color writes stay operator-only by convention until then.

## What changed

- `internal/registry/templates`: `Service`, validation (moved from `internal/operator`), the watch hub, `PlatformAttributes`, counters. `internal/operator` has no template code left.
- Settings: `--platform` (optional; token only from `DDTE_REGISTRY_PLATFORM_TOKEN`). The registry's default listen address is now `127.0.0.1:8445`, because 8444 is the TE agent's.
- TE agent: `--registry` (required), `--templates-file` (default `ddte-te-agent-templates.pb` in the working directory), `--platform-attributes` (default true), and `--attribute-poll` (was `registry-poll`). Platform use is in `platform_feed.go`, `platform_attributes.go` and, until package 6, `auth.go`.
- `ddtectl`: `--registry` / `DDTE_CTL_REGISTRY` (default `127.0.0.1:8445`); `color list|get|set|delete`; `intent-template` commands dial the registry.
- Compose, Helm and the e2e stack run `ddte-registry` in dev mode with its own `registry` schema in the existing Postgres database and `--platform` set. The agent's template file is `/tmp` (Compose) or an emptyDir (Helm).
- Comment-only proto change on `WatchTemplates` (`api/CHANGELOG.md`).

## How it behaves

- **Validation.** Templates compile against the built-in fields always. With no platform, a template naming an operator attribute is refused, with a message saying a platform is needed. With a platform, names are checked by a runtime gRPC call; if it fails the attribute template is refused (message says the registry could not be read) and the registry still starts and accepts built-in-only templates.
- **Colors.** Non-zero; the template must exist; priorities 0 to 7, hold never weaker than setup; association disjoint, co-routed or unset. Deleting a template a color uses is `FAILED_PRECONDITION` naming the colors (Postgres restrict, `23001`).
- **WatchTemplates.** Told after commit only. Every message is the whole set plus a version; the first message of a stream is the full set. A slow watcher skips intermediate versions, never queues.
- **Agent.** Reconnects with backoff (1s doubling to 30s), writes each set to disk (atomic rename, mode 0600) before applying it, loads the saved set at start so a restart with the registry down still serves. A template that cannot compile is logged, counted and left out; a request naming it gets `REASON_INVALID_REQUEST` with the reason. Ready needs the topology feed, a template set, and the attributes only if the platform poll is on.

## Interpretations to confirm

- **Version rule.** Versions are an ordering within one registry process, not durable. The agent treats the first message of every stream as authoritative and ignores an older one only within the same stream. A durable "ignore older than held" rule would make every agent ignore a registry that restarted with versions reset.
- `--platform-attributes` is my addition so "no platform" is runnable. The agent still needs the platform address for topology and identity until later packages.
- Colors are stored and delivered to agents but not used yet (color resolution is item 21).
- Counters are in-process with provisional names until roadmap 13: templates and colors set and deleted, watchers, messages sent, templates an agent could not compile.

## Tests

Integration (`-tags integration`, Postgres): lifecycle, invalid templates, no platform, fake platform up and down, colors and the rules, template in use, watcher sees the full set first and each change after commit, refused change sends nothing, shutdown ends streams; the registry over real gRPC. Agent: apply, save, backoff, first-message-replaces, restart with the registry down, no-platform agent refuses an attribute template and is ready, `Run` end to end. `ddtectl` colors against a fake registry. e2e stack test with a registry in process.
